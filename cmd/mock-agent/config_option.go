package main

import (
	"encoding/json"
	"strings"
)

// fixtureModels are the models the fixture's model option accepts. A request
// naming anything else is refused with -32602 and changes nothing, exactly as
// the wire contract requires.
var fixtureModels = []string{"deepseek-flash", "deepseek-v4-pro"}

// handleSetConfigOption is the fixture's session configuration surface. The
// model option accepts the fixture models and confirms the selection by
// reporting the full option state with the new current value; the v1 peer
// spells the option identifier `id` and the v2 peer `configId`, so both
// generations' decoders are exercised.
func handleSetConfigOption(req jsonRPCRequest, v2 bool) jsonRPCResponse {
	resp := jsonRPCResponse{JSONRPC: "2.0", ID: req.ID}
	var params struct {
		SessionID string          `json:"sessionId"`
		ConfigID  string          `json:"configId"`
		Type      string          `json:"type"`
		Value     json.RawMessage `json:"value"`
	}
	if json.Unmarshal(req.Params, &params) != nil || strings.TrimSpace(params.ConfigID) == "" {
		resp.Error = &jsonRPCError{Code: -32602, Message: "invalid session/set_config_option params"}
		return resp
	}
	value := configOptionValue(params.Type, params.Value)
	if params.ConfigID != "model" {
		resp.Error = &jsonRPCError{Code: -32602, Message: "unknown configId: " + params.ConfigID}
		return resp
	}
	for _, accepted := range fixtureModels {
		if value == accepted {
			resp.Result = modelOptionsResult(value, v2)
			return resp
		}
	}
	resp.Error = &jsonRPCError{Code: -32602, Message: "unknown model option: " + value}
	return resp
}

// configOptionValue reads the value id from either generation's spelling: the
// version 1 bare value, or the version 2 discriminated {type, value}.
func configOptionValue(valueType string, raw json.RawMessage) string {
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return strings.TrimSpace(text)
	}
	var typed struct {
		Value string `json:"value"`
	}
	if valueType == "id" && json.Unmarshal(raw, &typed) == nil {
		return strings.TrimSpace(typed.Value)
	}
	return ""
}

func modelOptionsResult(current string, v2 bool) json.RawMessage {
	identifier := "id"
	if v2 {
		identifier = "configId"
	}
	options := make([]map[string]string, 0, len(fixtureModels))
	for _, model := range fixtureModels {
		options = append(options, map[string]string{"value": model, "name": model})
	}
	option := map[string]interface{}{
		identifier:     "model",
		"name":         "Model",
		"type":         "select",
		"currentValue": current,
		"options":      options,
	}
	result, _ := json.Marshal(map[string]interface{}{"configOptions": []map[string]interface{}{option}})
	return result
}
