package httpapi

import (
	"github.com/gin-gonic/gin"
	"myai-knowledge/internal/governance"
)

// updateAdminSpace 仅供平台管理员更新空间名称、描述或归档状态；成功返回完整空间管理摘要。
func (h *handler) updateAdminSpace(c *gin.Context) {
	w, r := c.Writer, c.Request
	// 1. 解码 PATCH 字段并交由应用层验证平台权限、字段约束和状态流转。
	var in adminSpacePatchRequest
	if !h.decode(w, r, &in) {
		return
	}
	space, err := h.service.UpdateAdminSpace(r.Context(), cookieSecret(r), requestID(r), c.Param("space"), governance.SpaceMutation{
		Name: in.Name, Description: in.Description, Status: in.Status,
	})
	if err != nil {
		h.fail(w, r, err)
		return
	}
	// 2. 仅返回空间管理字段及 Owner/待处理邀请摘要，不返回内容或邀请秘密。
	writeJSON(w, 200, adminSpaceDTO(space))
}
