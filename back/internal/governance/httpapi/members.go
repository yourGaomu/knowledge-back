package httpapi

import (
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"myai-knowledge/internal/governance"
	"myai-knowledge/internal/httpserver"
)

type memberRoleRequest struct {
	Role string `json:"role"` // 必填的目标空间角色；Owner 只能通过转让授予。
}

type transferRequest struct {
	Target string `json:"target_user_id"` // 同空间另一有效成员的用户 UUID。
}

type inviteMembersRequest struct {
	Emails []string `json:"emails"` // 受邀邮箱，每批 1 至 50 项。
	Role   string   `json:"role"`   // Admin、Editor 或 Viewer，具体范围取决于邀请人权限。
}

type memberResponse struct {
	User     userRef   `json:"user"`      // 成员引用，含账号 UUID、昵称和邮箱。
	Role     string    `json:"role"`      // 成员当前的空间角色。
	JoinedAt time.Time `json:"joined_at"` // 建立成员关系的 UTC 时间。
}

type memberPage struct {
	Items []memberResponse `json:"items"`       // 按成员 UUID 排序的本页记录，无匹配项时为空列表。
	Next  *string          `json:"next_cursor"` // 有下一页时为本页末项 UUID，否则为 null。
}

type transferResponse struct {
	Owner         memberResponse `json:"owner"`          // 转让成功后的新 Owner。
	PreviousOwner memberResponse `json:"previous_owner"` // 转让后成为 Admin 的原 Owner。
}

type invitationFailure struct {
	Code    string `json:"code"`    // 此收件人未获签发的稳定错误码。
	Message string `json:"message"` // 可向调用方展示的安全说明。
}

type inviteBatchResponse struct {
	Results []invitationResult `json:"results"` // 按输入顺序返回每个受邀邮箱的处理结果。
}

// registerMembers 在 api 下注册成员和普通邀请接口，复用该组的治理中间件。
func (h *handler) registerMembers(api *gin.RouterGroup) {
	space := api.Group("/spaces/:space")
	httpserver.Read(space, "/members", h.listMembers)
	space.PATCH("/members/:user", h.changeRole)
	space.DELETE("/members/:user", h.removeMember)
	space.POST("/ownership-transfer", h.transfer)
	httpserver.Read(space, "/invitations", h.listInvites)
	space.POST("/invitations", h.inviteMembers)
	space.POST("/invitations/:invitation/resend", h.resendInvite)
	space.DELETE("/invitations/:invitation", h.revokeInvite)
}

// listMembers 接收空间 UUID 和可选的 cursor、q、role、page_size，返回成员分页或权限错误。
func (h *handler) listMembers(c *gin.Context) {
	w, r := c.Writer, c.Request
	q := r.URL.Query()
	limit := 20
	if v := q.Get("page_size"); v != "" {
		parsed, err := strconv.Atoi(v)
		if err != nil {
			h.fail(w, r, governance.ErrValidation)
			return
		}
		limit = parsed
	}
	items, err := h.service.ListMembers(r.Context(), cookieSecret(r), c.Param("space"), q.Get("cursor"), q.Get("q"), q.Get("role"), limit)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	page := memberPage{Items: make([]memberResponse, 0, len(items))}
	if len(items) > limit {
		cursor := items[limit-1].User.ID
		page.Next = &cursor
		items = items[:limit]
	}
	for _, m := range items {
		page.Items = append(page.Items, memberDTO(m))
	}
	writeJSON(w, 200, page)
}

// changeRole 接收空间 UUID、成员 UUID 和目标角色，返回更新后的成员或角色权限错误。
func (h *handler) changeRole(c *gin.Context) {
	w, r := c.Writer, c.Request
	var in memberRoleRequest
	if !h.decode(w, r, &in) {
		return
	}
	m, err := h.service.ChangeMemberRole(r.Context(), cookieSecret(r), c.Param("space"), c.Param("user"), in.Role, requestID(r))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, 200, memberDTO(m))
}

// removeMember 接收空间和成员 UUID，无请求体；移除成功返回 204。
func (h *handler) removeMember(c *gin.Context) {
	w, r := c.Writer, c.Request
	if err := h.service.RemoveMember(r.Context(), cookieSecret(r), c.Param("space"), c.Param("user"), requestID(r)); err != nil {
		h.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// transfer 只允许当前 Owner 指定同空间的目标用户 UUID；返回转让后的两条成员记录。
func (h *handler) transfer(c *gin.Context) {
	w, r := c.Writer, c.Request
	var in transferRequest
	if !h.decode(w, r, &in) {
		return
	}
	owner, previous, err := h.service.TransferOwnership(r.Context(), cookieSecret(r), c.Param("space"), in.Target, requestID(r))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, 200, transferResponse{Owner: memberDTO(owner), PreviousOwner: memberDTO(previous)})
}

// listInvites 接收空间 UUID 和可选的 status，返回权限范围内不含令牌的邀请记录。
func (h *handler) listInvites(c *gin.Context) {
	w, r := c.Writer, c.Request
	items, err := h.service.ListMemberInvites(r.Context(), cookieSecret(r), c.Param("space"), r.URL.Query().Get("status"))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	response := make([]invitationRecord, 0, len(items))
	for _, i := range items {
		response = append(response, inviteDTO(i))
	}
	writeJSON(w, 200, response)
}

// inviteMembers 接收空间 UUID、受邀邮箱和角色；签发批次返回 201 及逐项结果。
func (h *handler) inviteMembers(c *gin.Context) {
	w, r := c.Writer, c.Request
	var in inviteMembersRequest
	if !h.decode(w, r, &in) {
		return
	}
	items, err := h.service.InviteMembers(r.Context(), cookieSecret(r), c.Param("space"), in.Role, requestID(r), in.Emails)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	response := inviteBatchResponse{Results: make([]invitationResult, 0, len(items))}
	for _, i := range items {
		if i.Err != nil {
			_, code, message := publicFailure(i.Err)
			response.Results = append(response.Results, invitationResult{Email: i.Email, Error: &invitationFailure{Code: code, Message: message}})
		} else {
			response.Results = append(response.Results, h.issuedDTO(i.Invite))
		}
	}
	writeJSON(w, 201, response)
}

// resendInvite 接收空间和邀请 UUID，无请求体；成功返回替代链接，失败返回角色或状态错误。
func (h *handler) resendInvite(c *gin.Context) {
	w, r := c.Writer, c.Request
	i, err := h.service.ReissueMemberInvite(r.Context(), cookieSecret(r), c.Param("space"), c.Param("invitation"), requestID(r))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, 200, h.issuedDTO(i))
}

// revokeInvite 接收空间和邀请 UUID，无请求体；吊销成功返回 204。
func (h *handler) revokeInvite(c *gin.Context) {
	w, r := c.Writer, c.Request
	if err := h.service.RevokeMemberInvite(r.Context(), cookieSecret(r), c.Param("space"), c.Param("invitation"), requestID(r)); err != nil {
		h.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func memberDTO(m governance.Member) memberResponse {
	return memberResponse{User: userRef{ID: m.User.ID, DisplayName: m.User.DisplayName, Email: m.User.Email}, Role: m.Role, JoinedAt: m.JoinedAt.UTC()}
}

func inviteDTO(i governance.Invite) invitationRecord {
	return invitationRecord{pendingInviteResponse: pendingDTO(i), Role: i.Role, Status: i.State, CreatedAt: i.CreatedAt.UTC(),
		InvitedBy: userRef{ID: i.Inviter.ID, DisplayName: i.Inviter.DisplayName}}
}
