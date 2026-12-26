package mcp

import (
	"context"
	"io"
	"strings"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/gopherconjp/assie/internal/pkg/mcp/mcptest"
)

func TestServe(t *testing.T) {
	t.Parallel()
	server := func() *sdk.Server { return sdk.NewServer(&sdk.Implementation{Name: "s", Version: "1"}, nil) }
	client := mcptest.Connect(t, func(ctx context.Context, in io.Reader, out io.Writer) error {
		return Serve(ctx, in, out, server())
	})
	if got := client.InitializeResult().ServerInfo.Name; got != "s" {
		t.Errorf("server=%q", got)
	}
	if err := Serve(t.Context(), strings.NewReader("broken\n"), io.Discard, server()); err == nil {
		t.Error("broken input was accepted")
	}
}
