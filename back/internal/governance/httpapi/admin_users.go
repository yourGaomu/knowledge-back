package httpapi

import (
	"strconv"

	"github.com/gin-gonic/gin"
	"myai-knowledge/internal/governance"
)

// listAdminUsers 接收 cursor、q、status 和 page_size；仅平台管理员可查看账号及所属空间摘要。
func (h *handler) listAdminUsers(c *gin.Context) {
	w, r := c.Writer, c.Request
	// 1. 校验分页大小并调用应用层执行平台权限和筛选规则。
	q := r.URL.Query()
	limit := 20
	if value := q.Get("page_size"); value != "" {
		parsed, err := strconv.Atoi(value)
		if err != nil {
			h.fail(w, r, governance.ErrValidation)
			return
		}
		limit = parsed
	}
	users, err := h.service.ListAdminUsers(r.Context(), cookieSecret(r), q.Get("cursor"), q.Get("q"), q.Get("status"), limit)
	if err != nil {
		h.fail(w, r, err)
		return
	}

	// 2. 多取一条判断下一页，响应不包含密码、会话或其他认证材料。
	response := adminUserPage{Items: make([]adminUserResponse, 0, len(users))}
	if len(users) > limit {
		cursor := users[limit-1].ID
		response.Next = &cursor
		users = users[:limit]
	}
	for _, user := range users {
		response.Items = append(response.Items, adminUserDTO(user))
	}
	writeJSON(w, 200, response)
}

// inviteAdminUser 接收邮箱、活动空间 UUID 和角色；平台管理员只能签发 Admin、Editor 或 Viewer 邀请。
func (h *handler) inviteAdminUser(c *gin.Context) {
	w, r := c.Writer, c.Request
	// 1. 解码受邀邮箱及目标空间，应用层在事务内复核平台角色与空间状态。
	var in adminUserInviteRequest
	if !h.decode(w, r, &in) {
		return
	}
	invite, err := h.service.InviteAdminUserToSpace(r.Context(), cookieSecret(r), requestID(r), in.SpaceID, in.Email, in.Role)
	if err != nil {
		h.fail(w, r, err)
		return
	}

	// 2. 通过与空间成员邀请相同的一次性链接响应，不隐式授予受限库内容权限。
	writeJSON(w, 201, h.issuedDTO(invite))
}

// updateAdminUser 接收账号 UUID 和 status/platform_role 的可选变更，返回更新后的用户摘要。
func (h *handler) updateAdminUser(c *gin.Context) {
	w, r := c.Writer, c.Request
	// 1. 解码 PATCH 字段；账号禁用和平台角色变更由应用层在事务内复核。
	var in adminUserPatchRequest
	if !h.decode(w, r, &in) {
		return
	}
	user, err := h.service.UpdateAdminUser(r.Context(), cookieSecret(r), requestID(r), c.Param("user"), governance.AdminUserMutation{
		Status: in.Status, PlatformRole: in.PlatformRole,
	})
	if err != nil {
		h.fail(w, r, err)
		return
	}

	// 2. 返回账号及空间关系摘要，不回显口令、会话摘要或一次性邀请信息。
	writeJSON(w, 200, adminUserDTO(user))
}
