package model

// AppTool is one of an app's tools as a person gets it on the MCP endpoint
// (internal/appmcp): its name there (the app's slug, "__", the tool's own
// name), its description as cleaned, and whether the app says it only reads
// (a tool that does not asks for approval).
type AppTool struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	ReadOnly    bool   `json:"readOnly"`
}
