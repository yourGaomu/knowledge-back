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

type platformCredentialProbe struct {
	credential       StoredModelCredential // 平台共享凭证的修订摘要及密文。
	endpoint         ModelEndpoint         // 当前平台批准的目的端点配置。
	expectedRevision int64                 // 防止迟到的探测结果覆盖之后的轮换或撤销。
	capability       string                // 本次探测唯一使用的模型能力。
	modelID          string                // 可选的供应商测试模型。
}

type platformCredentialProbeKey struct{}

// VerifyPlatformModelCredential 使用固定合成输入检查平台共享凭证，不读取或发送知识库正文。
func (s *Service) VerifyPlatformModelCredential(ctx context.Context, secret, endpointID, requestID string, options CredentialProbeOptions) (CredentialCheck, error) {
	if !kbUUID(endpointID) {
		return CredentialCheck{}, ErrNotFound
	}
	digest, valid := digestSecret(secret)
	if !valid {
		return CredentialCheck{}, ErrUnauthenticated
	}
	identity, err := s.Identity(ctx, secret)
	if err != nil {
		return CredentialCheck{}, err
	}
	if identity.User.Role != PlatformAdmin {
		return CredentialCheck{}, ErrForbidden
	}
	if s.credentialVault == nil || s.probeRuntime == nil {
		return CredentialCheck{}, ErrModelCredentialUnavailable
	}

	// 1. 从权威目录读取当前活动端点和绑定凭证；浏览器不能提交目的 URL 或凭证 ID。
	var probe platformCredentialProbe
	err = s.store.ReadKB(ctx, func(r KBReader) error {
		endpoint, err := r.ModelEndpoint(ctx, endpointID)
		if err != nil {
			return err
		}
		if endpoint.Status != ModelEndpointActive {
			return ErrEndpointNotApproved
		}
		credential, err := r.PlatformModelCredential(ctx, endpointID, true)
		if errors.Is(err, ErrNotFound) {
			return ErrCredentialInvalid
		}
		if err != nil {
			return err
		}
		if credential.Status == CredentialRevoked || credential.Envelope == nil {
			return ErrCredentialInvalid
		}
		if credential.EndpointVersion != endpoint.Version {
			return ErrModelCredentialStale
		}
		capability := options.Capability
		if capability == "" {
			if len(endpoint.Capabilities) == 0 {
				return ErrEndpointNotApproved
			}
			capability = endpoint.Capabilities[0]
		}
		if !slices.Contains(endpoint.Capabilities, capability) {
			return ErrEndpointNotApproved
		}
		modelID := strings.TrimSpace(options.ModelID)
		if len(modelID) > 200 || strings.ContainsAny(modelID, "\t\r\n") {
			return ErrValidation
		}
		probe = platformCredentialProbe{credential: credential, endpoint: endpoint, expectedRevision: credential.Revision,
			capability: capability, modelID: modelID}
		return nil
	})
	if err != nil {
		return CredentialCheck{}, err
	}

	// 2. 通过与正式模型调用相同的出站边界发出最小合成请求。
	result := s.runPlatformCredentialProbe(ctx, secret, probe)

	// 3. 锁定凭证后复核端点、管理员和修订，再保存脱敏结果与审计。
	err = s.store.InWrite(ctx, func(tx Tx) error {
		actor, err := tx.Session(ctx, digest, now())
		if err != nil {
			return err
		}
		if actor.User.Role != PlatformAdmin {
			return ErrForbidden
		}
		endpoint, err := tx.ModelEndpoint(ctx, endpointID)
		if err != nil {
			return err
		}
		if endpoint.Status != ModelEndpointActive || endpoint.Version != probe.endpoint.Version {
			return ErrModelCredentialStale
		}
		if err := tx.LockModelCredential(ctx, "platform", probe.credential.ID); err != nil {
			return err
		}
		credential, err := tx.ModelCredential(ctx, "platform", probe.credential.ID, true)
		if err != nil {
			return err
		}
		if credential.Revision != probe.expectedRevision || credential.Status == CredentialRevoked || credential.EndpointVersion != endpoint.Version {
			return ErrModelCredentialStale
		}
		credential.LastVerify, credential.Revision = &result, credential.Revision+1
		if result.OK {
			credential.Status = CredentialActive
		} else if result.Code == ErrCredentialInvalid.Error() {
			credential.Status = CredentialInvalid
		}
		if err := tx.UpdateModelCredential(ctx, credential, probe.expectedRevision); err != nil {
			return err
		}
		return tx.AuditModelEndpoint(ctx, actor.User.ID, endpointID, requestID, "model.endpoint.shared_credential.verify",
			map[string]any{"credential_id": credential.ID, "endpoint_version": endpoint.Version, "revision": credential.Revision,
				"capability": probe.capability, "ok": result.OK, "latency_ms": result.LatencyMS, "code": result.Code})
	})
	if err != nil {
		return CredentialCheck{}, err
	}
	return result, nil
}

func (s *Service) runPlatformCredentialProbe(ctx context.Context, secret string, probe platformCredentialProbe) CredentialCheck {
	started := time.Now()
	nets, err := validateEndpointNetworks(probe.endpoint.Category, slices.Clone(probe.endpoint.InternalCIDRs))
	if err == nil {
		binding := modelruntime.Binding{SpaceID: "platform", EndpointID: probe.endpoint.ID, Version: probe.endpoint.Version,
			CredentialID: probe.credential.ID, Adapter: probe.endpoint.Adapter, BaseURL: probe.endpoint.BaseURL,
			InternalNets: nets, Model: probe.modelID}
		call := context.WithValue(ctx, platformCredentialProbeKey{}, platformCredentialProbeGate{service: s, secret: secret, probe: probe})
		err = s.probeRuntime.ProbeCredential(call, binding, modelruntime.Capability(probe.capability))
	}
	return credentialProbeResult(started, err)
}

type platformCredentialProbeGate struct {
	service *Service
	secret  string
	probe   platformCredentialProbe
}

// Authorize 只允许当前平台管理员对本次固定端点、凭证和能力解包共享 Key。
func (platformCredentialProbeGate) Authorize(ctx context.Context, binding modelruntime.Binding, capability modelruntime.Capability) (string, error) {
	gate, ok := ctx.Value(platformCredentialProbeKey{}).(platformCredentialProbeGate)
	if !ok {
		return "", ErrEgressNotAuthorized
	}
	probe := gate.probe
	if binding.SpaceID != "platform" || binding.EndpointID != probe.endpoint.ID || binding.Version != probe.endpoint.Version ||
		binding.CredentialID != probe.credential.ID || string(capability) != probe.capability ||
		binding.BaseURL != probe.endpoint.BaseURL || binding.Adapter != probe.endpoint.Adapter {
		return "", ErrEgressNotAuthorized
	}
	digest, valid := digestSecret(gate.secret)
	if !valid {
		return "", ErrEgressNotAuthorized
	}
	var key string
	err := gate.service.store.ReadKB(ctx, func(r KBReader) error {
		// 1. 权限检查后再读取实时端点和凭证修订，撤销或升级会终止本次出站。
		identity, err := r.Session(ctx, digest, now())
		if err != nil || identity.User.Role != PlatformAdmin {
			return ErrEgressNotAuthorized
		}
		endpoint, err := r.ModelEndpoint(ctx, binding.EndpointID)
		if err != nil || endpoint.Status != ModelEndpointActive || endpoint.Version != probe.endpoint.Version ||
			endpoint.BaseURL != binding.BaseURL || endpoint.Adapter != binding.Adapter || !slices.Contains(endpoint.Capabilities, string(capability)) {
			return ErrEgressNotAuthorized
		}
		credential, err := r.PlatformModelCredential(ctx, binding.EndpointID, true)
		if err != nil || credential.ID != binding.CredentialID || credential.Owner != "platform_shared" || credential.Status == CredentialRevoked ||
			credential.Revision != probe.expectedRevision || credential.EndpointVersion != endpoint.Version || credential.Envelope == nil {
			return ErrCredentialInvalid
		}
		nets, err := validateEndpointNetworks(endpoint.Category, slices.Clone(endpoint.InternalCIDRs))
		if err != nil || !slices.Equal(nets, binding.InternalNets) {
			return ErrEgressNotAuthorized
		}
		raw, err := gate.service.credentialVault.Open(modelKeyBinding(credential), *credential.Envelope)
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

func credentialProbeResult(started time.Time, err error) CredentialCheck {
	result := CredentialCheck{OK: err == nil, LatencyMS: time.Since(started).Milliseconds(), CheckedAt: now(), Message: "合成连接验证成功"}
	switch {
	case err == nil:
	case errors.Is(err, modelprovider.ErrCredentialRejected):
		result.Code, result.Message = ErrCredentialInvalid.Error(), "供应商拒绝了凭证"
	case errors.Is(err, modelprovider.ErrDenied):
		result.Code, result.Message = ErrEgressNotAuthorized.Error(), "外发权限或目的地址未获批准"
	case errors.Is(err, modelprovider.ErrLimited):
		result.Code, result.Message = ErrModelProbeBusy.Error(), "模型端点暂时限流"
	case errors.Is(err, context.DeadlineExceeded):
		result.Code, result.Message = "model_timeout", "模型请求在时限内未完成"
	case errors.Is(err, modelprovider.ErrGraphTruncated):
		result.Code, result.Message = graphFailure(err), "模型输出被截断，请检查模型的输出长度限制"
	case errors.Is(err, modelprovider.ErrGraphJSON):
		result.Code, result.Message = graphFailure(err), "模型没有输出约定的 JSON 数组"
	case errors.Is(err, modelprovider.ErrGraphEvidence):
		result.Code, result.Message = graphFailure(err), "输出的图谱证据无法在合成原文中核验"
	default:
		result.Code, result.Message = ErrModelProbeFailed.Error(), "模型连接验证失败，请检查端点与测试模型"
	}
	return result
}
