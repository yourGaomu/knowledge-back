package httpapi

import (
	"time"

	"myai-knowledge/internal/governance"
)

type loginRequest struct {
	Email    string `json:"email"`    // 必填账号邮箱，由应用层规范化。
	Password string `json:"password"` // 必填密码，不记录、不回显。
}

type spaceCreateRequest struct {
	Name        string `json:"name"`        // 必填的空间展示名称，最多 120 个字符。
	Description string `json:"description"` // 可选的空间描述，最多 1000 个字符。
	OwnerEmail  string `json:"owner_email"` // 必填的首位 Owner 受邀邮箱。
}

type reissueRequest struct {
	OwnerEmail string `json:"owner_email"` // 必填的替代邀请受邀邮箱。
}

type adminSpacePatchRequest struct {
	Name        *string `json:"name"`        // 可选空间名称；未传不修改，传入空值会被拒绝。
	Description *string `json:"description"` // 可选空间描述；未传不修改，空字符串表示清空。
	Status      *string `json:"status"`      // 可选状态，仅支持 active 或 archived；待 Owner 激活空间不可手动切换。
}

type adminUserInviteRequest struct {
	Email   string `json:"email"`    // 必填受邀邮箱，按大小写无关方式规范化。
	SpaceID string `json:"space_id"` // 必填活动空间 UUID；平台管理员不因此获得该空间内容权限。
	Role    string `json:"role"`     // 必填空间角色，仅允许 admin、editor 或 viewer。
}

type adminUserPatchRequest struct {
	Status       *string `json:"status"`        // 可选账号状态；仅允许 active 或 disabled。
	PlatformRole *string `json:"platform_role"` // 可选实例角色；仅允许 platform_admin 或 none。
}

type profilePatchRequest struct {
	DisplayName string `json:"display_name"` // 必填新显示名称，最多 120 个字符；邮箱和角色不可修改。
}

type changePasswordRequest struct {
	CurrentPassword string `json:"current_password"` // 必填当前密码，仅用于校验，不写入日志或审计。
	NewPassword     string `json:"new_password"`     // 必填新密码，需符合实例公开的密码策略。
}

type acceptRequest struct {
	DisplayName string `json:"display_name"` // 新账号必填的昵称，已验证的现有账号不使用。
	Password    string `json:"password"`     // 新账号必填的密码，需符合公开密码策略。
}

type userRef struct {
	ID          string `json:"id"`              // 账号 UUID。
	DisplayName string `json:"display_name"`    // 管理端展示的昵称。
	Email       string `json:"email,omitempty"` // 仅在对应响应允许披露时返回邮箱。
}

type userResponse struct {
	userRef                 // 账号的公开引用字段。
	Status       string     `json:"status"`        // 账号生命周期状态。
	PlatformRole string     `json:"platform_role"` // 实例级角色，不自动授予知识访问权。
	CreatedAt    time.Time  `json:"created_at"`    // 账号创建的 UTC 时间。
	LastLoginAt  *time.Time `json:"last_login_at"` // 最近一次成功登录 UTC 时间；从未登录时为 null。
}

type spaceResponse struct {
	ID          string    `json:"id"`          // 空间 UUID。
	Name        string    `json:"name"`        // 空间展示名称。
	Description string    `json:"description"` // 空间描述，未设置时为空字符串。
	Status      string    `json:"status"`      // 空间状态：pending_owner、active 或 archived。
	CreatedAt   time.Time `json:"created_at"`  // 创建的 UTC 时间。
	UpdatedAt   time.Time `json:"updated_at"`  // 更新的 UTC 时间。
}

type membershipResponse struct {
	Space       spaceResponse `json:"space"`       // 当前账号可以访问的空间信息。
	Role        string        `json:"role"`        // 当前账号在该空间的角色。
	Permissions []string      `json:"permissions"` // 已实现且对该成员有效的操作权限键。
}

type meResponse struct {
	User        userResponse         `json:"user"`        // 当前账号的公开信息。
	Memberships []membershipResponse `json:"memberships"` // 活动空间成员关系，无记录时返回空列表。
	CSRFToken   string               `json:"csrf_token"`  // 带会话的写请求通过 X-CSRF-Token 请求头回传。
}

type pendingInviteResponse struct {
	ID        string    `json:"id"`         // 邀请记录 UUID，不是邀请令牌。
	Email     string    `json:"email"`      // 用于接受邀请的绑定邮箱。
	ExpiresAt time.Time `json:"expires_at"` // 到期 UTC 时间，达到该时间即失效。
}

type adminSpaceResponse struct {
	spaceResponse                        // 空间的基础属性。
	Owner         *userRef               `json:"owner"`                    // 唯一 Owner 的账号引用，待激活时为 null。
	Pending       *pendingInviteResponse `json:"pending_owner_invitation"` // 待激活邀请的非秘密字段，无邀请时为 null。
	Members       int                    `json:"member_count"`             // 当前成员关系数量。
	KBs           int                    `json:"kb_count"`                 // 空间内知识库数量。
}

type adminUserSpaceResponse struct {
	SpaceID   string `json:"space_id"`   // 用户所属空间 UUID。
	SpaceName string `json:"space_name"` // 用户所属空间名称。
	Role      string `json:"role"`       // 用户在该空间中的当前角色。
}

type adminUserResponse struct {
	userResponse                          // 账号基础公开字段和最近登录时间。
	Spaces       []adminUserSpaceResponse `json:"spaces"` // 当前账号的空间成员关系，无关系时为空数组。
}

type publicInvitationResponse struct {
	Email       string    `json:"email"`          // 规范化的受邀邮箱。
	SpaceName   string    `json:"space_name"`     // 向受邀人展示的空间名称。
	Role        string    `json:"role"`           // 接受邀请后获得的空间角色。
	InviterName string    `json:"inviter_name"`   // 签发人的展示昵称。
	ExpiresAt   time.Time `json:"expires_at"`     // 到期 UTC 时间，达到该时间即失效。
	Existing    bool      `json:"account_exists"` // 是否已有账号，已有账号须先登录。
}

type invitationRecord struct {
	pendingInviteResponse           // 邀请 ID、受邀邮箱和到期时间。
	Role                  string    `json:"role"`       // 邀请对应的目标空间角色。
	Status                string    `json:"status"`     // 邀请状态：pending、accepted、revoked 或 expired。
	InvitedBy             userRef   `json:"invited_by"` // 签发人引用，不返回签发人邮箱。
	CreatedAt             time.Time `json:"created_at"` // 签发的 UTC 时间。
}

type invitationResult struct {
	Email      string             `json:"email"`                // 用于人工交付邀请的受邀邮箱。
	OK         bool               `json:"ok"`                   // 签发事务成功提交后为 true。
	Invitation *invitationRecord  `json:"invitation,omitempty"` // 签发成功时返回的非秘密邀请信息。
	InviteURL  string             `json:"invite_url,omitempty"` // 仅签发时返回的含令牌链接。
	Error      *invitationFailure `json:"error,omitempty"`      // 已完成批次中的单邮箱签发失败信息。
}

type createSpaceResponse struct {
	Space           adminSpaceResponse `json:"space"`            // 新建的待激活空间。
	OwnerInvitation invitationResult   `json:"owner_invitation"` // 首位 Owner 邀请结果和一次性链接。
}

type spacePage struct {
	Items []adminSpaceResponse `json:"items"`       // 按 UUID 排序的本页空间管理记录。
	Next  *string              `json:"next_cursor"` // 有下一页时为本页末项 UUID，否则为 null。
}

type adminUserPage struct {
	Items []adminUserResponse `json:"items"`       // 当前页的平台账号及空间关系摘要。
	Next  *string             `json:"next_cursor"` // 下一页游标；末页为 null。
}

type apiError struct {
	Code      string `json:"code"`              // 稳定的机器可读错误码。
	Message   string `json:"message"`           // 脱敏后可展示的错误提示。
	RequestID string `json:"request_id"`        // 用于定位运行日志的请求关联 ID。
	Details   any    `json:"details,omitempty"` // 经允许返回的结构化边界信息，不含凭证或内容正文。
}

type errorBody struct {
	Error apiError `json:"error"` // 公开错误信息，不含内部诊断数据。
}

func spaceDTO(s governance.Space) spaceResponse {
	return spaceResponse{ID: s.ID, Name: s.Name, Description: s.Description, Status: s.Status, CreatedAt: s.CreatedAt.UTC(), UpdatedAt: s.UpdatedAt.UTC()}
}

func pendingDTO(i governance.Invite) pendingInviteResponse {
	return pendingInviteResponse{ID: i.ID, Email: i.Email, ExpiresAt: i.ExpiresAt.UTC()}
}

func adminSpaceDTO(s governance.AdminSpace) adminSpaceResponse {
	item := adminSpaceResponse{spaceResponse: spaceDTO(s.Space), Members: s.Members, KBs: s.KBs}
	if s.Pending != nil {
		pending := pendingDTO(*s.Pending)
		item.Pending = &pending
	}
	if s.Owner != nil {
		item.Owner = &userRef{ID: s.Owner.ID, DisplayName: s.Owner.DisplayName, Email: s.Owner.Email}
	}
	return item
}

func meDTO(i governance.Identity, documents, search bool, features ...bool) meResponse {
	mcpEnabled := len(features) > 0 && features[0]
	metadataEnabled := search && len(features) > 1 && features[1]
	modelsEnabled := len(features) > 2 && features[2] && i.AuthMethod == governance.AuthMethodSession
	items := make([]membershipResponse, 0, len(i.Memberships))
	for _, m := range i.Memberships {
		// 1. 先下发所有已注册治理接口都支持的只读基础权限。
		permissions := []string{"space.view", "member.view", "kb.view"}
		if search {
			permissions = append(permissions, "search.debug")
		}
		if mcpEnabled {
			permissions = append(permissions, "mcp.view", "mcp.self_manage")
		}
		// 2. 文档权限只在文档服务已装配时开放；Viewer 仅保留读取和预览能力。
		if documents {
			permissions = append(permissions, "doc.view", "batch.view")
			if m.Role != governance.Viewer {
				permissions = append(permissions, "doc.create", "doc.retry", "doc.download", "doc.new_version", "doc.reparse", "batch.manage")
				permissions = append(permissions, "chunk.edit", "chunk.toggle")
				if metadataEnabled {
					permissions = append(permissions, "doc.edit_metadata")
				}
			}
		}
		// 3. 空间管理和审计查询权限遵循 Owner/Admin 边界；未注册的模型和 MCP 工具权限仍不下发。
		if m.Role == governance.Owner || m.Role == governance.Admin {
			permissions = append(permissions, "member.manage", "kb.create", "kb.manage_access", "audit.view")
			if metadataEnabled {
				permissions = append(permissions, "schema.manage")
			}
			if mcpEnabled {
				permissions = append(permissions, "mcp.manage")
			}
			if modelsEnabled {
				permissions = append(permissions, "model.view", "model.manage", "kb.update_settings")
			}
			if documents {
				permissions = append(permissions, "doc.withdraw", "doc.delete")
				if search {
					permissions = append(permissions, "doc.restore")
				}
			}
		}
		items = append(items, membershipResponse{Space: spaceDTO(m.Space), Role: m.Role, Permissions: permissions})
	}
	u := i.User
	csrfToken := ""
	if i.AuthMethod == governance.AuthMethodSession {
		csrfToken = governance.CSRFToken(i.Secret)
	}
	return meResponse{User: userResponse{userRef: userRef{ID: u.ID, Email: u.Email, DisplayName: u.DisplayName}, Status: u.Status, PlatformRole: u.Role, CreatedAt: u.CreatedAt.UTC(), LastLoginAt: u.LastLoginAt}, Memberships: items, CSRFToken: csrfToken}
}

func adminUserDTO(u governance.AdminUser) adminUserResponse {
	spaces := make([]adminUserSpaceResponse, 0, len(u.Spaces))
	for _, item := range u.Spaces {
		spaces = append(spaces, adminUserSpaceResponse{SpaceID: item.SpaceID, SpaceName: item.SpaceName, Role: item.Role})
	}
	return adminUserResponse{userResponse: userResponse{userRef: userRef{ID: u.ID, Email: u.Email, DisplayName: u.DisplayName}, Status: u.Status, PlatformRole: u.Role, CreatedAt: u.CreatedAt.UTC(), LastLoginAt: u.LastLoginAt}, Spaces: spaces}
}
