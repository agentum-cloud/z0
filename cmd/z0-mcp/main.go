// Command z0-mcp is an MCP server for a z0 service: two tools, open and run, that read z0 Hypermedia.
// Z0_URL is the entry URL of the service. It speaks MCP on stdin and stdout; its log goes to stderr.
package main

import (
	"context"
	"log"
	"os"

	"github.com/agentum-cloud/z0/cmd/z0-mcp/server"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func main() {
	log.SetOutput(os.Stderr)
	srv, err := server.New(os.Getenv("Z0_URL"))
	if err != nil {
		log.Fatal(err)
	}
	if err := srv.Run(context.Background(), &mcp.StdioTransport{}); err != nil {
		log.Fatal(err)
	}
}
