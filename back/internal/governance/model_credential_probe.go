package governance

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"myai-knowledge/internal/credentialcrypt"
	"myai-knowledge/internal/modelprovider"
	"myai-knowledge/internal/modelruntime"
)

// credentialProbe 是从 PostgreSQL 及本次写入请求解析的单次合成探测快照。
type credentialProbe struct {
	credential       StoredModelCredential // 授权范围、凭证版本和密文。
	endpoint         ModelEndpoint         // 当前已批准的端点配置。
	expectedRevision int64                 // 本次验证所要求的存储修订，0 表示尚未创建。
	policyVersion    int64                 // 必须保持不变的空间策略版本。
	capability       string                // 此次出站的唯一授权能力。
	modelID          string                // 可选的合成测试模型标识。
	candidate        bool                  // 是否验证尚未提交的新 Key。
}

// VerifySpaceModelCredential 使用现有密钥执行一次合成请求。
// 入参为浏览器会话、空间/凭证/请求 UUID 及可选测试模型。返回脱敏结果及耗时。
func (s *Service) VerifySpaceModelCredential(ctx context.Context, secret, space, id, requestID string, options CredentialProbeOptions) (CredentialCheck, error) {
	if !kbUUID(id) {
		return CredentialCheck{}, ErrNotFound
	}
	// 1. 读取当前凭证与批准端点，不使用前端传来的目标地址。
	var probe credentialProbe
	err := s.readSpaceModels(ctx, secret, space, func(r KBReader, _ User) error {
		item, err := r.ModelCredential(ctx, space, id, true)
		if err != nil {
			return err
		}
		if item.Status == CredentialRevoked || item.Envelope == nil {
			return ErrCredentialInvalid
		}
		endpoint, err := spaceModelEndpoint(ctx, r, space, item.EndpointID)
		if err != nil {
			return err
		}
		probe = credentialProbe{credential: item, endpoint: endpoint, expectedRevision: item.Revision}
		return nil
	})
	if err != nil {
		return CredentialCheck{}, err
	}
	probe, err = s.prepareCredentialProbe(ctx, secret, probe, options)
	if err != nil {
		return CredentialCheck{}, err
	}
	// 2. 出站期间不持有数据库事务，授权与密钥在真正请求前再次读取。
	result := s.runCredentialProbe(ctx, secret, probe)
	// 3. 归档结果前检查旧修订和端点；较早的探测不得覆盖刚轮换的 Key。
	err = s.writeSpaceModels(ctx, secret, space, func(tx Tx, actor User) error {
		current, err := currentProbeEndpoint(ctx, tx, probe)
		if err != nil {
			return err
		}
		if err := verifyCurrentProbePolicy(ctx, tx, probe, current); err != nil {
			return err
		}
		item, err := tx.ModelCredential(ctx, space, id, true)
		if err != nil {
			return err
		}
		if item.Revision != probe.expectedRevision || item.Status == CredentialRevoked {
			return ErrModelCredentialStale
		}
		item.LastVerify, item.Revision = &result, item.Revision+1
		if result.OK {
			item.Status = CredentialActive
		} else if result.Code == ErrCredentialInvalid.Error() {
			item.Status = CredentialInvalid
		}
		if err := tx.UpdateModelCredential(ctx, item, probe.expectedRevision); err != nil {
			return err
		}
		return recordCredentialProbe(ctx, tx, actor, requestID, probe, result)
	})
	if err != nil {
		return CredentialCheck{}, err
	}
	return result, nil
}

func (s *Service) prepareCredentialProbe(ctx context.Context, secret string, probe credentialProbe, options CredentialProbeOptions) (credentialProbe, error) {
	modelID := strings.TrimSpace(options.ModelID)
	if len(modelID) > 200 || strings.ContainsAny(modelID, "\t\r\n") {
		return probe, ErrValidation
	}
	err := s.readSpaceModels(ctx, secret, probe.credential.SpaceID, func(r KBReader, _ User) error {
		// 1. 选择已获授权的能力；请求指定能力时禁止自动选择另一能力。
		endpoint, err := currentProbeEndpoint(ctx, r, probe)
		if err != nil {
			return err
		}
		policy, err := r.ModelEgressPolicy(ctx, probe.credential.SpaceID)
		if err != nil {
			return err
		}
		capability := options.Capability
		if capability == "" {
			for _, candidate := range endpoint.Capabilities {
				if modelEgressAllowed(policy, endpoint, candidate) {
					capability = candidate
					break
				}
			}
		}
		if !modelEgressAllowed(policy, endpoint, capability) {
			return ErrEgressNotAuthorized
		}
		probe.policyVersion, probe.capability, probe.modelID = policy.Version, capability, modelID
		return nil
	})
	return probe, err
}

func currentProbeEndpoint(ctx context.Context, r KBReader, probe credentialProbe) (ModelEndpoint, error) {
	endpoint, err := spaceModelEndpoint(ctx, r, probe.credential.SpaceID, probe.endpoint.ID)
	if err != nil {
		return ModelEndpoint{}, err
	}
	if endpoint.Version != probe.credential.EndpointVersion || endpoint.Version != probe.endpoint.Version {
		return ModelEndpoint{}, ErrModelCredentialStale
	}
	return endpoint, nil
}

func verifyCurrentProbePolicy(ctx context.Context, r KBReader, probe credentialProbe, endpoint ModelEndpoint) error {
	policy, err := r.ModelEgressPolicy(ctx, probe.credential.SpaceID)
	if err != nil {
		return err
	}
	if !modelEgressAllowed(policy, endpoint, probe.capability) ||
		endpoint.Category == ModelEndpointExternal && policy.Version != probe.policyVersion {
		return ErrEgressNotAuthorized
	}
	return nil
}

type credentialProbeGate struct {
	service *Service        // 权威身份和凭证存储。
	secret  string          // 本次浏览器会话，禁止作为出站密钥。
	probe   credentialProbe // 本次合成验证的不可变权限和凭证快照。
}

type credentialProbeContextKey struct{}

// Authorize 只为当前合成验证的端点、凭证和用途提供 Key。入参来自模型运行时。
func (credentialProbeGate) Authorize(ctx context.Context, binding modelruntime.Binding, capability modelruntime.Capability) (key string, err error) {
	gate, ok := ctx.Value(credentialProbeContextKey{}).(credentialProbeGate)
	if !ok {
		return "", ErrEgressNotAuthorized
	}
	probe := gate.probe
	if binding.SpaceID != probe.credential.SpaceID || binding.EndpointID != probe.endpoint.ID ||
		binding.Version != probe.endpoint.Version || binding.CredentialID != probe.credential.ID || string(capability) != probe.capability {
		return "", ErrEgressNotAuthorized
	}
	err = gate.service.readSpaceModels(ctx, gate.secret, binding.SpaceID, func(r KBReader, _ User) error {
		// 1. 重查会话、当前端点与空间授权；凭证状态或修订变化时禁止网络访问。
		endpoint, err := currentProbeEndpoint(ctx, r, probe)
		if err != nil {
			return err
		}
		if err := verifyCurrentProbePolicy(ctx, r, probe, endpoint); err != nil {
			return err
		}
		item := probe.credential
		if probe.expectedRevision != 0 {
			current, err := r.ModelCredential(ctx, binding.SpaceID, binding.CredentialID, !probe.candidate)
			if err != nil {
				return err
			}
			if current.Revision != probe.expectedRevision || current.Status == CredentialRevoked {
				return ErrModelCredentialStale
			}
			if !probe.candidate {
				item = current
			}
		}
		// 2. 只在权限成立后按完整 AAD 解包。明文切片即时清理。
		if item.Envelope == nil {
			return ErrCredentialInvalid
		}
		raw, err := gate.service.credentialVault.Open(modelKeyBinding(item), *item.Envelope)
		if err != nil {
			return err
		}
		key = string(raw)
		credentialcrypt.Erase(raw)
		return nil
	})
	if err != nil {
		return "", err
	}
	return key, nil
}

func (s *Service) runCredentialProbe(ctx context.Context, secret string, probe credentialProbe) CredentialCheck {
	// 1. 构造严格绑定的运行时，通过统一出站边界执行单次合成验证。
	start := now()
	nets, err := validateEndpointNetworks(probe.endpoint.Category, slices.Clone(probe.endpoint.InternalCIDRs))
	if err == nil {
		binding := modelruntime.Binding{SpaceID: probe.credential.SpaceID, EndpointID: probe.endpoint.ID,
			Version: probe.endpoint.Version, CredentialID: probe.credential.ID, Adapter: probe.endpoint.Adapter,
			BaseURL: probe.endpoint.BaseURL, InternalNets: nets, Model: probe.modelID}
		call := context.WithValue(ctx, credentialProbeContextKey{}, credentialProbeGate{service: s, secret: secret, probe: probe})
		err = s.probeRuntime.ProbeCredential(call, binding, modelruntime.Capability(probe.capability))
	}
	result := CredentialCheck{OK: err == nil, LatencyMS: time.Since(start).Milliseconds(), CheckedAt: now(), Message: "合成连接验证成功"}
	switch {
	case err == nil:
	case errors.Is(err, modelprovider.ErrCredentialRejected):
		result.Code, result.Message = ErrCredentialInvalid.Error(), "供应商拒绝了凭证"
	case errors.Is(err, modelprovider.ErrDenied):
		result.Code, result.Message = ErrEgressNotAuthorized.Error(), "外发权限或目的地址未获批准"
	case errors.Is(err, modelprovider.ErrLimited):
		result.Code, result.Message = ErrModelProbeBusy.Error(), "模型端点暂时限流"
	default:
		result.Code, result.Message = ErrModelProbeFailed.Error(), "模型连接验证失败，请检查端点与测试模型"
	}
	return result
}

func (s *Service) auditCredentialProbe(ctx context.Context, secret, requestID string, probe credentialProbe, result CredentialCheck) error {
	return s.writeSpaceModels(ctx, secret, probe.credential.SpaceID, func(tx Tx, actor User) error {
		return recordCredentialProbe(ctx, tx, actor, requestID, probe, result)
	})
}

func recordCredentialProbe(ctx context.Context, tx Tx, actor User, requestID string, probe credentialProbe, result CredentialCheck) error {
	status := "success"
	if !result.OK {
		status = "failed"
		if result.Code == ErrEgressNotAuthorized.Error() {
			status = "denied"
		}
	}
	return tx.AuditSpaceModel(ctx, actor.ID, probe.credential.SpaceID, requestID, "model.credential.verify", probe.credential.ID,
		status, map[string]any{"endpoint_id": probe.endpoint.ID, "endpoint_version": probe.endpoint.Version,
			"capability": probe.capability, "latency_ms": result.LatencyMS, "code": result.Code})
}

func credentialCheckError(code string) error {
	switch code {
	case ErrCredentialInvalid.Error():
		return ErrCredentialInvalid
	case ErrEgressNotAuthorized.Error():
		return ErrEgressNotAuthorized
	case ErrModelProbeBusy.Error():
		return ErrModelProbeBusy
	default:
		return ErrModelProbeFailed
	}
}
