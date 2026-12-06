// Package frames holds the gateway's start probe of Nebari Frames. Agents
// reach Frames through the connector broker, as the built-in connector
// frames (internal/gateway). It imports no go-sdk: the server command
// imports it, and a local build must not link the MCP SDK.
package frames
