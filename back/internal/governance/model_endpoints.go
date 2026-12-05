package governance

import (
	"context"
	"errors"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"myai-knowledge/internal/modelegress"
	"myai-knowledge/internal/modelprovider"
)

const (
	ModelEndpointExternal = "external" // 需空间逐能力授权后才允许向公网外发。
	ModelEndpointInternal = "internal" // 仅允许访问提交时登记的企业私有 CIDR。
	ModelEndpointActive   = "active"   // 已批准，可在符合授权时使用。
	ModelEndpointDisabled = "disabled" // 暂停使用；不删除现存凭据或绑定。
)

// EndpointSpaceScope 描述平台批准该端点可供哪些空间选择。
type EndpointSpaceScope struct {
	Mode     string   `json:"mode"`      // all 表示全部活动空间，selected 表示仅列出的空间 UUID。
	SpaceIDs []string `json:"space_ids"` // selected 范围中的空间 UUID；all 时必须为空。
}

// ModelEndpoint 描述平台审核的供应商端点；不包含 API Key 或凭证密文。
type ModelEndpoint struct {
	ID                        string             `json:"id"`                          // 端点 UUID。
	Name                      string             `json:"name"`                        // 平台展示名称，按实例唯一。
	Adapter                   string             `json:"adapter"`                     // 已注册的 Provider 适配器标识。
	BaseURL                   string             `json:"base_url"`                    // 已审核的 HTTPS Base URL，不含查询参数、用户信息或片段。
	Host                      string             `json:"host"`                        // 由 BaseURL 解析出的主机名，供列表展示。
	Category                  string             `json:"category"`                    // external 或 internal。
	Capabilities              []string           `json:"capabilities"`                // adapter 实际实现的能力子集。
	Version                   int                `json:"version"`                     // 配置修订号；任一安全相关字段变化均递增。
	Status                    string             `json:"status"`                      // active 或 disabled。
	AllowedSpaces             EndpointSpaceScope `json:"allowed_spaces"`              // 平台限制的可选空间范围。
	InternalCIDRs             []string           `json:"internal_cidrs"`              // internal 端点可达的私有 CIDR；external 必须为空。
	SharedCredentialAvailable bool               `json:"shared_credential_available"` // 是否存在平台共享凭证；不表示凭证当前可用于已变更的端点版本。
	CreatedBy                 User               `json:"created_by"`                  // 首次登记的平台管理员摘要。
	CreatedAt                 time.Time          `json:"created_at"`                  // 首次登记时间。
	UpdatedAt                 time.Time          `json:"updated_at"`                  // 最近一次配置更新时间。
}

// ModelEndpointInput 是平台管理员创建端点时的白名单配置。
type ModelEndpointInput struct {
	Name              string   `json:"name"`                // 必填，最多 80 个 Unicode 字符。
	Adapter           string   `json:"adapter"`             // 必填，必须与所选能力存在已注册协议组合。
	BaseURL           string   `json:"base_url"`            // 必填，只接受受控 HTTPS Base URL。
	Category          string   `json:"category"`            // 必填：external 或 internal。
	Capabilities      []string `json:"capabilities"`        // 必填，所选适配器已注册能力的非空子集。
	Status            string   `json:"status"`              // 必填：active 或 disabled。
	AllowedSpacesMode string   `json:"allowed_spaces_mode"` // 必填：all 或 selected。
	AllowedSpaceIDs   []string `json:"allowed_space_ids"`   // selected 时必填；all 时必须为空。
	InternalCIDRs     []string `json:"internal_cidrs"`      // internal 时必填且限私有网段；external 时必须为空。
	SharedAPIKey      string   `json:"shared_api_key"`      // 可选的平台共享密钥，仅本次请求接收并以信封加密保存。
}

// ModelEndpointPatch 描述平台管理员修改端点时允许更新的字段；nil 表示保持原值。
type ModelEndpointPatch struct {
	Name              *string   `json:"name"`                // 可选新展示名称。
	Adapter           *string   `json:"adapter"`             // 可选新 Provider 适配器。
	BaseURL           *string   `json:"base_url"`            // 可选新 Base URL；变更会递增端点版本。
	Category          *string   `json:"category"`            // 可选新网络分类。
	Capabilities      *[]string `json:"capabilities"`        // 可选新能力集合。
	Status            *string   `json:"status"`              // 可选启停状态。
	AllowedSpacesMode *string   `json:"allowed_spaces_mode"` // 可选空间可用范围模式。
	AllowedSpaceIDs   *[]string `json:"allowed_space_ids"`   // 可选允许空间列表。
	InternalCIDRs     *[]string `json:"internal_cidrs"`      // 可选内网端点私有 CIDR 白名单。
	SharedAPIKey      *string   `json:"shared_api_key"`      // 可选的新平台共享密钥；空字符串不变更，非空时轮换并绑定新端点版本。
}

// ModelEndpointReader 定义平台批准的端点目录读取边界。
type ModelEndpointReader interface {
	// ModelEndpoints 返回已登记端点，按稳定 UUID 顺序排序；不含凭证材料。
	ModelEndpoints(context.Context) ([]ModelEndpoint, error)
	// ModelEndpoint 返回指定端点或 ErrNotFound。
	ModelEndpoint(context.Context, string) (ModelEndpoint, error)
}

// ModelEndpointWriter 定义受平台治理事务保护的端点目录写入。
type ModelEndpointWriter interface {
	// SaveModelEndpoint 创建或更新端点；重名返回 ErrModelEndpointName。
	SaveModelEndpoint(context.Context, ModelEndpoint, bool) error
}

// ListModelEndpoints 仅允许平台管理员读取已审核端点目录。
func (s *Service) ListModelEndpoints(ctx context.Context, secret string) ([]ModelEndpoint, error) {
	// 1. 通过权威会话确认平台管理员身份，不把端点目录开放给空间角色。
	identity, err := s.Identity(ctx, secret)
	if err != nil {
		return nil, err
	}
	if identity.User.Role != PlatformAdmin {
		return nil, ErrForbidden
	}
	// 2. 从受信存储读取批准端点，不返回任何凭证。
	reader, ok := s.store.(ModelEndpointReader)
	if !ok {
		return nil, ErrNotFound
	}
	return reader.ModelEndpoints(ctx)
}

// CreateModelEndpoint 由平台管理员登记供应商端点、协议能力、空间范围和内网目的 CIDR。
func (s *Service) CreateModelEndpoint(ctx context.Context, secret, requestID string, in ModelEndpointInput) (ModelEndpoint, error) {
	var endpoint ModelEndpoint
	// 1. 先验证平台管理员身份，避免向未授权调用方暴露端点字段校验和功能状态。
	digest, valid := digestSecret(secret)
	if !valid {
		return endpoint, ErrUnauthenticated
	}
	identity, err := s.Identity(ctx, secret)
	if err != nil {
		return endpoint, err
	}
	if identity.User.Role != PlatformAdmin {
		return endpoint, ErrForbidden
	}
	if err := validateModelEndpointInput(&in); err != nil {
		return endpoint, err
	}
	if in.SharedAPIKey != "" && s.credentialVault == nil {
		return endpoint, ErrModelCredentialUnavailable
	}
	endpoint = endpointFromInput(in)
	endpoint.ID, endpoint.Version = uuid.NewString(), 1
	endpoint.CreatedAt, endpoint.UpdatedAt = now(), now()
	// 3. 在平台治理写事务内复核管理员身份，原子保存目录和脱敏审计。
	err = s.store.InWrite(ctx, func(tx Tx) error {
		currentIdentity, err := tx.Session(ctx, digest, now())
		if err != nil {
			return err
		}
		if currentIdentity.User.Role != PlatformAdmin {
			return ErrForbidden
		}
		if err := validateEndpointSpaceScope(ctx, tx, endpoint.AllowedSpaces); err != nil {
			return err
		}
		endpoint.CreatedBy = currentIdentity.User
		if err := tx.SaveModelEndpoint(ctx, endpoint, true); err != nil {
			return err
		}
		changes := endpointAuditChanges(endpoint)
		if in.SharedAPIKey != "" {
			if err := savePlatformModelCredential(ctx, tx, s.credentialVault, currentIdentity.User, endpoint, in.SharedAPIKey, nil); err != nil {
				return err
			}
			endpoint.SharedCredentialAvailable = true
			changes["shared_credential_configured"] = true
		}
		return tx.AuditModelEndpoint(ctx, currentIdentity.User.ID, endpoint.ID, requestID, "model.endpoint.create", changes)
	})
	return endpoint, err
}

// UpdateModelEndpoint 合并平台端点 PATCH；安全相关字段变化统一递增版本并记录审计。
func (s *Service) UpdateModelEndpoint(ctx context.Context, secret, requestID, id string, patch ModelEndpointPatch) (ModelEndpoint, error) {
	var result ModelEndpoint
	identity, err := s.Identity(ctx, secret)
	if err != nil {
		return result, err
	}
	if identity.User.Role != PlatformAdmin {
		return result, ErrForbidden
	}
	if !kbUUID(id) {
		return result, ErrNotFound
	}
	if patch.SharedAPIKey != nil && *patch.SharedAPIKey == "" {
		patch.SharedAPIKey = nil
	}
	if patch.Name == nil && patch.Adapter == nil && patch.BaseURL == nil && patch.Category == nil && patch.Capabilities == nil &&
		patch.Status == nil && patch.AllowedSpacesMode == nil && patch.AllowedSpaceIDs == nil && patch.InternalCIDRs == nil && patch.SharedAPIKey == nil {
		return result, ErrValidation
	}
	if patch.SharedAPIKey != nil && *patch.SharedAPIKey != "" && !validModelKey(*patch.SharedAPIKey) {
		return result, ErrValidation
	}
	if patch.SharedAPIKey != nil && *patch.SharedAPIKey != "" && s.credentialVault == nil {
		return result, ErrModelCredentialUnavailable
	}
	digest, valid := digestSecret(secret)
	if !valid {
		return result, ErrUnauthenticated
	}
	// 1. 在同一写事务内校验管理员、读取旧值并合并可选字段，防止越权或丢失并发更新。
	err = s.store.InWrite(ctx, func(tx Tx) error {
		identity, err := tx.Session(ctx, digest, now())
		if err != nil {
			return err
		}
		if identity.User.Role != PlatformAdmin {
			return ErrForbidden
		}
		endpoint, err := tx.ModelEndpoint(ctx, id)
		if err != nil {
			return err
		}
		creator := endpoint.CreatedBy
		sharedCredentialAvailable := endpoint.SharedCredentialAvailable
		before := endpointAuditSummary(endpoint)
		applyModelEndpointPatch(&endpoint, patch)
		in := modelEndpointInputFrom(endpoint)
		if err := validateModelEndpointInput(&in); err != nil {
			return err
		}
		if err := validateEndpointSpaceScope(ctx, tx, EndpointSpaceScope{Mode: in.AllowedSpacesMode, SpaceIDs: in.AllowedSpaceIDs}); err != nil {
			return err
		}
		endpoint = endpointFromInput(in)
		endpoint.ID, endpoint.CreatedBy, endpoint.CreatedAt = id, creator, before.CreatedAt
		endpoint.SharedCredentialAvailable = sharedCredentialAvailable
		endpoint.Version = before.Version
		if patch.Name != nil || patch.Adapter != nil || patch.BaseURL != nil || patch.Category != nil || patch.Capabilities != nil ||
			patch.Status != nil || patch.AllowedSpacesMode != nil || patch.AllowedSpaceIDs != nil || patch.InternalCIDRs != nil {
			endpoint.Version++
		}
		endpoint.UpdatedAt = now()
		if err := tx.SaveModelEndpoint(ctx, endpoint, false); err != nil {
			return err
		}
		if patch.SharedAPIKey != nil && *patch.SharedAPIKey != "" {
			if err := savePlatformModelCredential(ctx, tx, s.credentialVault, identity.User, endpoint, *patch.SharedAPIKey, nil); err != nil {
				return err
			}
			endpoint.SharedCredentialAvailable = true
		}
		result = endpoint
		after := endpointAuditSummary(endpoint)
		changes := map[string]any{"version_before": before.Version, "version_after": after.Version,
			"category_before": before.Category, "category_after": after.Category,
			"status_before": before.Status, "status_after": after.Status,
			"base_url_changed":          before.BaseURLHash != after.BaseURLHash,
			"name_changed":              before.NameHash != after.NameHash,
			"adapter_changed":           before.AdapterHash != after.AdapterHash,
			"capabilities_changed":      before.CapabilitiesHash != after.CapabilitiesHash,
			"space_scope_changed":       before.SpaceScopeHash != after.SpaceScopeHash,
			"internal_networks_changed": before.InternalNetworksHash != after.InternalNetworksHash,
			"shared_credential_rotated": patch.SharedAPIKey != nil && *patch.SharedAPIKey != ""}
		return tx.AuditModelEndpoint(ctx, identity.User.ID, endpoint.ID, requestID, "model.endpoint.update", changes)
	})
	return result, err
}

// validateEndpointSpaceScope 确认 selected 范围内的每个空间都存在且当前处于活动状态。
func validateEndpointSpaceScope(ctx context.Context, tx Tx, scope EndpointSpaceScope) error {
	// 1. all 模式由平台目录运行时按当前活动空间计算，不在登记时固化空间清单。
	if scope.Mode == "all" {
		return nil
	}
	// 2. selected 模式只允许绑定活动空间；未知或已归档空间统一作为参数错误处理。
	for _, id := range scope.SpaceIDs {
		space, err := tx.Space(ctx, id)
		if errors.Is(err, ErrNotFound) || err == nil && space.Status != Active {
			return ErrValidation
		}
		if err != nil {
			return err
		}
	}
	return nil
}

type modelEndpointAuditView struct {
	Version              int
	Category             string
	Status               string
	BaseURLHash          string
	NameHash             string
	AdapterHash          string
	CapabilitiesHash     string
	SpaceScopeHash       string
	InternalNetworksHash string
	CreatedAt            time.Time
}

func endpointAuditSummary(endpoint ModelEndpoint) modelEndpointAuditView {
	// 1. 审计只保留不可逆 Base URL 摘要和稳定配置字段，不写内网主机或 CIDR。
	return modelEndpointAuditView{Version: endpoint.Version, Category: endpoint.Category, Status: endpoint.Status,
		BaseURLHash: batchFingerprint(endpoint.BaseURL), NameHash: batchFingerprint(endpoint.Name), AdapterHash: batchFingerprint(endpoint.Adapter),
		CapabilitiesHash: batchFingerprint(endpoint.Capabilities), SpaceScopeHash: batchFingerprint(endpoint.AllowedSpaces),
		InternalNetworksHash: batchFingerprint(endpoint.InternalCIDRs), CreatedAt: endpoint.CreatedAt}
}

func endpointAuditChanges(endpoint ModelEndpoint) map[string]any {
	view := endpointAuditSummary(endpoint)
	return map[string]any{"version": view.Version, "category": view.Category, "status": view.Status,
		"base_url_hash": view.BaseURLHash, "name_hash": view.NameHash, "adapter_hash": view.AdapterHash,
		"capabilities_hash": view.CapabilitiesHash, "space_scope_hash": view.SpaceScopeHash,
		"internal_networks_hash": view.InternalNetworksHash}
}

func endpointFromInput(in ModelEndpointInput) ModelEndpoint {
	parsed, _ := url.Parse(in.BaseURL)
	return ModelEndpoint{Name: strings.TrimSpace(in.Name), Adapter: in.Adapter, BaseURL: strings.TrimSuffix(strings.TrimSpace(in.BaseURL), "/"),
		Host: strings.ToLower(parsed.Hostname()), Category: in.Category, Capabilities: slices.Clone(in.Capabilities), Status: in.Status,
		AllowedSpaces: EndpointSpaceScope{Mode: in.AllowedSpacesMode, SpaceIDs: slices.Clone(in.AllowedSpaceIDs)}, InternalCIDRs: slices.Clone(in.InternalCIDRs)}
}

func modelEndpointInputFrom(endpoint ModelEndpoint) ModelEndpointInput {
	return ModelEndpointInput{Name: endpoint.Name, Adapter: endpoint.Adapter, BaseURL: endpoint.BaseURL, Category: endpoint.Category,
		Capabilities: slices.Clone(endpoint.Capabilities), Status: endpoint.Status, AllowedSpacesMode: endpoint.AllowedSpaces.Mode,
		AllowedSpaceIDs: slices.Clone(endpoint.AllowedSpaces.SpaceIDs), InternalCIDRs: slices.Clone(endpoint.InternalCIDRs)}
}

func applyModelEndpointPatch(endpoint *ModelEndpoint, patch ModelEndpointPatch) {
	// 1. PATCH 中 nil 表示保留原值；显式空数组允许清空可选范围字段。
	if patch.Name != nil {
		endpoint.Name = *patch.Name
	}
	if patch.Adapter != nil {
		endpoint.Adapter = *patch.Adapter
	}
	if patch.BaseURL != nil {
		endpoint.BaseURL = *patch.BaseURL
	}
	if patch.Category != nil {
		endpoint.Category = *patch.Category
	}
	if patch.Capabilities != nil {
		endpoint.Capabilities = slices.Clone(*patch.Capabilities)
	}
	if patch.Status != nil {
		endpoint.Status = *patch.Status
	}
	if patch.AllowedSpacesMode != nil {
		endpoint.AllowedSpaces.Mode = *patch.AllowedSpacesMode
	}
	if patch.AllowedSpaceIDs != nil {
		endpoint.AllowedSpaces.SpaceIDs = slices.Clone(*patch.AllowedSpaceIDs)
	}
	if patch.InternalCIDRs != nil {
		endpoint.InternalCIDRs = slices.Clone(*patch.InternalCIDRs)
	}
}

func validateModelEndpointInput(in *ModelEndpointInput) error {
	// 1. 检查必填字段、枚举及可选共享密钥长度。
	in.Name = strings.TrimSpace(in.Name)
	in.BaseURL = strings.TrimSpace(in.BaseURL)
	if !validText(in.Name, 80) || !utf8.ValidString(in.Name) || in.Adapter == "" || len(in.BaseURL) > 2048 ||
		(in.Category != ModelEndpointExternal && in.Category != ModelEndpointInternal) ||
		(in.Status != ModelEndpointActive && in.Status != ModelEndpointDisabled) ||
		(in.SharedAPIKey != "" && !validModelKey(in.SharedAPIKey)) {
		return ErrValidation
	}
	if in.Capabilities == nil {
		return ErrValidation
	}
	// 2. 通过 Provider 工厂确认 adapter/capability 确有实现，不接受任意网络协议组合。
	factories, err := modelprovider.NewFactories()
	if err != nil || len(in.Capabilities) == 0 || len(in.Capabilities) > 5 {
		return ErrValidation
	}
	seenCapabilities := make(map[string]struct{}, len(in.Capabilities))
	for _, capability := range in.Capabilities {
		if _, exists := seenCapabilities[capability]; exists {
			return ErrValidation
		}
		seenCapabilities[capability] = struct{}{}
		if _, ok := factories.Protocol(modelprovider.Capability(capability), in.Adapter); !ok {
			return ErrValidation
		}
	}
	slices.Sort(in.Capabilities)
	// 3. 规范化允许空间列表；全空间模式不接受残留的选择项。
	switch in.AllowedSpacesMode {
	case "all":
		if len(in.AllowedSpaceIDs) != 0 {
			return ErrValidation
		}
		in.AllowedSpaceIDs = []string{}
	case "selected":
		if len(in.AllowedSpaceIDs) == 0 || len(in.AllowedSpaceIDs) > 500 {
			return ErrValidation
		}
		seen := make(map[string]struct{}, len(in.AllowedSpaceIDs))
		for i, id := range in.AllowedSpaceIDs {
			id = strings.ToLower(strings.TrimSpace(id))
			if !kbUUID(id) {
				return ErrValidation
			}
			if _, exists := seen[id]; exists {
				return ErrValidation
			}
			seen[id] = struct{}{}
			in.AllowedSpaceIDs[i] = id
		}
	default:
		return ErrValidation
	}
	if in.Category == ModelEndpointExternal && in.InternalCIDRs == nil {
		in.InternalCIDRs = []string{}
	}
	// 4. 内网 URL 只有显式私有 CIDR 白名单才可登记；公网端点不得附带私网例外。
	internalNets, err := validateEndpointNetworks(in.Category, in.InternalCIDRs)
	if err != nil {
		return err
	}
	// 5. 复用统一出站构造器验证 HTTPS、主机、端口、路径和固定协议操作；不发起网络请求。
	parsed, err := url.Parse(in.BaseURL)
	if err != nil || parsed.Hostname() == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.ForceQuery || parsed.Fragment != "" {
		return ErrValidation
	}
	for _, capability := range in.Capabilities {
		protocol, ok := factories.Protocol(modelprovider.Capability(capability), in.Adapter)
		if !ok {
			return ErrValidation
		}
		if _, err := modelegress.New(modelegress.Config{BaseURL: in.BaseURL, Operation: protocol.Operation, InternalNets: internalNets,
			Authorize: func(context.Context) (string, error) { return "validation-only-key", nil }}); err != nil {
			return ErrValidation
		}
	}
	return nil
}

func validateEndpointNetworks(category string, values []string) ([]netip.Prefix, error) {
	private := []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8"), netip.MustParsePrefix("172.16.0.0/12"),
		netip.MustParsePrefix("192.168.0.0/16"), netip.MustParsePrefix("fc00::/7")}
	if category == ModelEndpointExternal && len(values) != 0 || len(values) > 32 || (category == ModelEndpointInternal && len(values) == 0) {
		return nil, ErrValidation
	}
	seen := make(map[string]struct{}, len(values))
	prefixes := make([]netip.Prefix, 0, len(values))
	for i, value := range values {
		prefix, err := netip.ParsePrefix(strings.TrimSpace(value))
		if err != nil || prefix != prefix.Masked() || !slices.ContainsFunc(private, func(allowed netip.Prefix) bool {
			return prefix.Bits() >= allowed.Bits() && allowed.Contains(prefix.Addr())
		}) {
			return nil, ErrValidation
		}
		canonical := prefix.String()
		if _, exists := seen[canonical]; exists {
			return nil, ErrValidation
		}
		seen[canonical] = struct{}{}
		values[i] = canonical
		prefixes = append(prefixes, prefix)
	}
	return prefixes, nil
}
