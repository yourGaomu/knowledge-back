package governance

import (
	"context"
	"errors"
	"slices"
	"strings"
)

// SpaceModelsEnabled 无入参，返回当前服务是否具有凭证加密能力。
func (s *Service) SpaceModelsEnabled() bool { return s.credentialVault != nil && s.probeRuntime != nil }

// SpaceModelEndpoints 返回空间 Owner/Admin 当前可选的批准端点。
// 入参为浏览器会话和空间 UUID；不返回平台私网 CIDR 或凭证。
func (s *Service) SpaceModelEndpoints(ctx context.Context, secret, space string) ([]ModelEndpoint, error) {
	out := []ModelEndpoint{}
	err := s.readSpaceModels(ctx, secret, space, func(r KBReader, _ User) error {
		// 1. 按平台准入范围筛选，其他空间的端点不进入响应。
		endpoints, err := r.ModelEndpoints(ctx)
		if err != nil {
			return err
		}
		for _, endpoint := range endpoints {
			if approvedModelEndpoint(endpoint, space) {
				out = append(out, endpoint)
			}
		}
		return nil
	})
	return out, err
}

// SpaceEgressPolicy 返回空间当前的外发设置，清单只含与端点现行版本匹配的授权。
// 入参为浏览器会话和空间 UUID；缺省出参为外发关闭及空授权列表。
func (s *Service) SpaceEgressPolicy(ctx context.Context, secret, space string) (out ModelEgressPolicy, err error) {
	err = s.readSpaceModels(ctx, secret, space, func(r KBReader, _ User) error {
		// 1. 从同一快照筛掉已停用、版本变化或不再向本空间开放的授权。
		policy, err := r.ModelEgressPolicy(ctx, space)
		if err != nil {
			return err
		}
		endpoints, err := r.ModelEndpoints(ctx)
		if err != nil {
			return err
		}
		current := make(map[string]ModelEndpoint, len(endpoints))
		for _, endpoint := range endpoints {
			current[endpoint.ID] = endpoint
		}
		policy.Grants = slices.DeleteFunc(policy.Grants, func(grant ModelEgressGrant) bool {
			endpoint := current[grant.EndpointID]
			return !approvedModelEndpoint(endpoint, space) || endpoint.Version != grant.EndpointVersion
		})
		out = policy
		return nil
	})
	return
}

// UpdateSpaceEgressPolicy 原子替换当前空间的外发配置和审计。
// 入参为会话、空间 UUID、请求 UUID、外部开关和端点能力列表；出参为已保存的策略版本。
func (s *Service) UpdateSpaceEgressPolicy(ctx context.Context, secret, space, requestID string, enabled bool, inputs []ModelEgressGrant) (out ModelEgressPolicy, err error) {
	if len(inputs) > 500 {
		return out, ErrValidation
	}
	err = s.writeSpaceModels(ctx, secret, space, func(tx Tx, actor User) error {
		// 1. 每项授权都必须对应本空间可用的外部端点及已登记能力。
		grants := make([]ModelEgressGrant, 0, len(inputs))
		seen := make(map[string]bool, len(inputs))
		for _, input := range inputs {
			id := strings.ToLower(input.EndpointID)
			if !kbUUID(id) || input.EndpointVersion < 0 || seen[id] || len(input.Capabilities) < 1 || len(input.Capabilities) > 5 {
				return ErrValidation
			}
			seen[id] = true
			endpoint, err := spaceModelEndpoint(ctx, tx, space, id)
			if err != nil {
				return err
			}
			if endpoint.Category != ModelEndpointExternal {
				return ErrValidation
			}
			if input.EndpointVersion > 0 && input.EndpointVersion != endpoint.Version {
				return ErrModelCredentialStale
			}
			capabilities := slices.Clone(input.Capabilities)
			slices.Sort(capabilities)
			unique := slices.Compact(capabilities)
			if len(unique) != len(capabilities) ||
				slices.ContainsFunc(capabilities, func(capability string) bool { return !slices.Contains(endpoint.Capabilities, capability) }) {
				return ErrValidation
			}
			grants = append(grants, ModelEgressGrant{EndpointID: id, EndpointVersion: endpoint.Version, Capabilities: capabilities})
		}
		// 2. 将端点版本和策略版本持久化；地址或范围变化不沿用旧授权。
		current, err := tx.ModelEgressPolicy(ctx, space)
		if err != nil {
			return err
		}
		at := now()
		out = ModelEgressPolicy{ExternalEnabled: enabled, Grants: grants, Version: current.Version + 1, UpdatedBy: actor, UpdatedAt: &at}
		if err := tx.SaveModelEgressPolicy(ctx, space, out); err != nil {
			return err
		}
		return tx.AuditSpaceModel(ctx, actor.ID, space, requestID, "model.egress.update", space, "success",
			map[string]any{"external_enabled": enabled, "version": out.Version, "grant_count": len(grants)})
	})
	return
}

func (s *Service) readSpaceModels(ctx context.Context, secret, space string, fn func(KBReader, User) error) error {
	digest, valid := digestSecret(secret)
	if !valid {
		return ErrUnauthenticated
	}
	if !kbUUID(space) {
		return ErrNotFound
	}
	return s.store.ReadKB(ctx, func(r KBReader) error {
		actor, err := s.spaceModelActor(ctx, r, digest, space)
		if err != nil {
			return err
		}
		return fn(r, actor)
	})
}

func (s *Service) writeSpaceModels(ctx context.Context, secret, space string, fn func(Tx, User) error) error {
	digest, valid := digestSecret(secret)
	if !valid {
		return ErrUnauthenticated
	}
	if !kbUUID(space) {
		return ErrNotFound
	}
	return s.store.InWrite(ctx, func(tx Tx) error {
		actor, err := s.spaceModelActor(ctx, tx, digest, space)
		if err != nil {
			return err
		}
		return fn(tx, actor)
	})
}

func (s *Service) spaceModelActor(ctx context.Context, r KBReader, digest []byte, space string) (User, error) {
	// 1. 只允许活动空间的 Owner/Admin 通过浏览器会话管理外发与凭证。
	identity, err := r.Session(ctx, digest, now())
	if err != nil {
		return User{}, err
	}
	membership, err := membershipFor(identity, space)
	if err != nil {
		return User{}, err
	}
	if identity.AuthMethod != AuthMethodSession || !kbManager(membership.Role) {
		return User{}, ErrForbidden
	}
	if !s.SpaceModelsEnabled() {
		return User{}, ErrModelCredentialUnavailable
	}
	return identity.User, nil
}

func approvedModelEndpoint(endpoint ModelEndpoint, space string) bool {
	return endpoint.Status == ModelEndpointActive && (endpoint.AllowedSpaces.Mode == "all" ||
		(endpoint.AllowedSpaces.Mode == "selected" && slices.Contains(endpoint.AllowedSpaces.SpaceIDs, space)))
}

func spaceModelEndpoint(ctx context.Context, r SpaceModelReader, space, id string) (ModelEndpoint, error) {
	endpoint, err := r.ModelEndpoint(ctx, id)
	if errors.Is(err, ErrNotFound) || err == nil && !approvedModelEndpoint(endpoint, space) {
		return ModelEndpoint{}, ErrEndpointNotApproved
	}
	return endpoint, err
}

func modelEgressAllowed(policy ModelEgressPolicy, endpoint ModelEndpoint, capability string) bool {
	if !slices.Contains(endpoint.Capabilities, capability) {
		return false
	}
	if endpoint.Category == ModelEndpointInternal {
		return true
	}
	return endpoint.Category == ModelEndpointExternal && policy.ExternalEnabled &&
		slices.ContainsFunc(policy.Grants, func(grant ModelEgressGrant) bool {
			return grant.EndpointID == endpoint.ID && grant.EndpointVersion == endpoint.Version &&
				slices.Contains(grant.Capabilities, capability)
		})
}
