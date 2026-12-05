package httpapi

import (
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"myai-knowledge/internal/governance"
	"myai-knowledge/internal/httpserver"
)

// metadataFieldResponse 是已持久化的自定义元数据字段响应对象。
type metadataFieldResponse struct {
	Key         string                       `json:"key"`                   // 稳定字段键，创建后不可修改。
	Label       string                       `json:"label"`                 // 用户界面展示名称。
	Type        governance.MetadataFieldType `json:"type"`                  // keyword、number、date 或 boolean。
	Required    bool                         `json:"required"`              // 文档写入时是否必须提供值。
	Filterable  bool                         `json:"filterable"`            // 是否允许作为受限检索过滤条件。
	Description string                       `json:"description,omitempty"` // 可选说明文本。
	EnumValues  []string                     `json:"enum_values,omitempty"` // keyword 可选值枚举；其他类型为空。
	CreatedAt   time.Time                    `json:"created_at"`            // 字段首次创建时间，UTC。
}

// builtinMetadataResponse 描述服务端固定提供的内置元数据字段。
type builtinMetadataResponse struct {
	Key   string                       `json:"key"`   // 内置字段键。
	Label string                       `json:"label"` // 简体中文展示名称。
	Type  governance.MetadataFieldType `json:"type"`  // keyword、number、date 或 boolean。
}

// metadataSchemaResponse 是知识库 Schema 读取或更新成功后的响应。
type metadataSchemaResponse struct {
	Version int                       `json:"version"` // 乐观并发版本；更新后单调递增。
	Fields  []metadataFieldResponse   `json:"fields"`  // 自定义字段，无字段时为空数组。
	Builtin []builtinMetadataResponse `json:"builtin"` // 固定内置字段，不可通过更新接口修改。
}

// metadataFieldRequest 描述知识库管理员提交的单个自定义字段定义。
type metadataFieldRequest struct {
	Key         string                       `json:"key"`                   // 必填唯一键，格式 [a-z][a-z0-9_]{0,39}。
	Label       string                       `json:"label"`                 // 必填显示名，最多 50 个 Unicode 字符。
	Type        governance.MetadataFieldType `json:"type"`                  // 必填字段值类型。
	Required    *bool                        `json:"required"`              // 必填布尔值；区分 false 和字段缺失。
	Filterable  *bool                        `json:"filterable"`            // 必填布尔值；区分 false 和字段缺失。
	Description string                       `json:"description,omitempty"` // 可选说明，最多 200 个 Unicode 字符。
	EnumValues  []string                     `json:"enum_values,omitempty"` // keyword 类型可选枚举，最多 50 项；其他类型须为空。
}

// metadataSchemaUpdateRequest 是整体替换 Schema 的请求体。
type metadataSchemaUpdateRequest struct {
	Fields                *[]metadataFieldRequest `json:"fields"`                  // 必须提供完整字段列表；显式空数组表示清空所有自定义字段。
	ExpectedSchemaVersion *int                    `json:"expected_schema_version"` // 必须匹配当前版本，避免并发覆盖。
}

// registerMetadataSchema 在知识库治理路由下注册 Schema 读取和整体更新接口。
func (h *handler) registerMetadataSchema(kbs *gin.RouterGroup) {
	httpserver.Read(kbs, "/:kb/metadata-fields", h.getMetadataSchema)
	kbs.PUT("/:kb/metadata-fields", h.updateMetadataSchema)
}

// getMetadataSchema 接收空间/知识库路径，要求当前成员具备库内容读取权限，返回字段定义和内置字段。
func (h *handler) getMetadataSchema(c *gin.Context) {
	schema, err := h.service.GetMetadataSchema(c.Request.Context(), cookieSecret(c.Request), c.Param("space"), c.Param("kb"))
	if err != nil {
		h.fail(c.Writer, c.Request, err)
		return
	}
	writeJSON(c.Writer, http.StatusOK, metadataSchemaDTO(schema))
}

// updateMetadataSchema 接收完整字段列表及 expected_schema_version；仅知识库 Owner/Admin 可修改。
func (h *handler) updateMetadataSchema(c *gin.Context) {
	var request metadataSchemaUpdateRequest
	if !h.decode(c.Writer, c.Request, &request) {
		return
	}
	if request.Fields == nil || request.ExpectedSchemaVersion == nil {
		h.fail(c.Writer, c.Request, governance.ErrValidation)
		return
	}
	fields := make([]governance.MetadataFieldInput, 0, len(*request.Fields))
	for _, field := range *request.Fields {
		if field.Required == nil || field.Filterable == nil {
			h.fail(c.Writer, c.Request, governance.ErrValidation)
			return
		}
		fields = append(fields, governance.MetadataFieldInput{Key: field.Key, Label: field.Label, Type: field.Type,
			Required: *field.Required, Filterable: *field.Filterable, Description: field.Description, EnumValues: field.EnumValues})
	}
	schema, err := h.service.UpdateMetadataSchema(c.Request.Context(), cookieSecret(c.Request), c.Param("space"), c.Param("kb"),
		requestID(c.Request), *request.ExpectedSchemaVersion, fields)
	if err != nil {
		h.fail(c.Writer, c.Request, err)
		return
	}
	writeJSON(c.Writer, http.StatusOK, metadataSchemaDTO(schema))
}

// metadataSchemaDTO 将领域 Schema 转换成不含内部存储标识的 HTTP 响应。
func metadataSchemaDTO(schema governance.MetadataSchema) metadataSchemaResponse {
	fields := make([]metadataFieldResponse, 0, len(schema.Fields))
	for _, field := range schema.Fields {
		fields = append(fields, metadataFieldResponse{Key: field.Key, Label: field.Label, Type: field.Type,
			Required: field.Required, Filterable: field.Filterable, Description: field.Description,
			EnumValues: field.EnumValues, CreatedAt: field.CreatedAt.UTC()})
	}
	builtin := make([]builtinMetadataResponse, 0, len(schema.Builtin))
	for _, field := range schema.Builtin {
		builtin = append(builtin, builtinMetadataResponse{Key: field.Key, Label: field.Label, Type: field.Type})
	}
	return metadataSchemaResponse{Version: schema.Version, Fields: fields, Builtin: builtin}
}
