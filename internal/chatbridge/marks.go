package chatbridge

import (
	"encoding/json"
	"strings"
)

// TapasServer is the name pi-setup.mjs gives Tapas's MCP endpoint in pi's
// mcp.json. Only its results are read for marks: another server could claim
// a plan of Tapas's.
const TapasServer = "tapas"

// tapasToolPrefix starts the name pi gives a tool of that server.
const tapasToolPrefix = "mcp__" + TapasServer + "__"

// Kinds of a Tapas tool call the browser shows apart from a plain result.
const (
	// MarkApproval is a change held for the person's approval: its plan.
	MarkApproval = "approval"
	// MarkDenied is a call the platform's policy refused.
	MarkDenied = "denied"
)

// toolMetadata is what the browser is told about a tool call besides its
// result, as the part's toolMetadata: {"tapas": {"kind": ..., ...}} for a
// Tapas tool's plan waiting for approval ({planId, approveUrl}), a call
// that was held open until its plan was decided ({planId, held: true}) or a
// call the policy denied ({message}). Nil for every other call.
//
// The mark is the MCP result's structured content, which pi keeps in two
// places: while the tool runs, in the result's structuredContent (pi's MCP
// adapter puts the server's whole result there); once saved, only in the
// details, where chat-results.mjs copies it. details is read first. The
// result of a held call has no mark of its own: chat-results.mjs writes
// {planId, state: "held"} in its details.
func toolMetadata(toolName string, isError bool, details, structured json.RawMessage) map[string]any {
	var d struct {
		StructuredContent json.RawMessage `json:"structuredContent"`
	}
	if !fromTapas(toolName, details) {
		return nil
	}
	_ = json.Unmarshal(details, &d)
	raw := d.StructuredContent
	if len(raw) == 0 {
		var r struct {
			StructuredContent json.RawMessage `json:"structuredContent"`
		}
		_ = json.Unmarshal(structured, &r)
		raw = r.StructuredContent
	}
	var m struct {
		State      string `json:"state"`
		PlanID     string `json:"planId"`
		ApproveURL string `json:"approveUrl"`
		Outcome    string `json:"outcome"`
		Message    string `json:"message"`
	}
	if json.Unmarshal(raw, &m) != nil {
		return nil
	}
	switch {
	case !isError && m.State == "awaiting_approval" && m.PlanID != "":
		mark := map[string]any{"kind": MarkApproval, "planId": m.PlanID}
		if m.ApproveURL != "" {
			mark["approveUrl"] = m.ApproveURL
		}
		return map[string]any{"tapas": mark}
	// Held until decided: the result, or the error, is the decision's.
	case m.State == "held" && m.PlanID != "":
		return map[string]any{"tapas": map[string]any{"kind": MarkApproval, "planId": m.PlanID, "held": true}}
	// broker.DeniedOutcome, not imported: the bridge runs in the chat app.
	case isError && m.Outcome == "denied_policy" && m.Message != "":
		return map[string]any{"tapas": map[string]any{"kind": MarkDenied, "message": m.Message}}
	}
	return nil
}

// fromTapas reports whether a tool call is one of the Tapas server's, by
// the server pi names in its details, or by the tool's name when the
// details name none.
func fromTapas(toolName string, details json.RawMessage) bool {
	var d struct {
		Server string `json:"server"`
	}
	_ = json.Unmarshal(details, &d)
	return d.Server == TapasServer || d.Server == "" && strings.HasPrefix(toolName, tapasToolPrefix)
}

// heldMark is the mark of a Tapas tool call that is held open for its
// plan's approval, {"kind": "approval", "planId", "approveUrl"?, "held":
// true}, read from what the call says while it runs: Tapas sends the plan as
// the message of a progress notification, which pi's MCP adapter gives as
// the one text block of a partial result. Nil for any other update.
func heldMark(toolName string, details, content json.RawMessage) map[string]any {
	if !fromTapas(toolName, details) {
		return nil
	}
	bs := blocks(content)
	if len(bs) != 1 || bs[0].Type != "text" {
		return nil
	}
	var m struct {
		State      string `json:"state"`
		PlanID     string `json:"planId"`
		ApproveURL string `json:"approveUrl"`
	}
	if json.Unmarshal([]byte(bs[0].Text), &m) != nil || m.State != "awaiting_approval" || m.PlanID == "" {
		return nil
	}
	mark := map[string]any{"kind": MarkApproval, "planId": m.PlanID, "held": true}
	if m.ApproveURL != "" {
		mark["approveUrl"] = m.ApproveURL
	}
	return mark
}
