package mcp

import (
	"io"
	"strings"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestServe(t *testing.T) {
	t.Parallel()
	for in, ok := range map[string]bool{"": true, "broken\n": false} {
		err := Serve(t.Context(), strings.NewReader(in), io.Discard, sdk.NewServer(&sdk.Implementation{Name: "s", Version: "1"}, nil))
		if (err == nil) != ok {
			t.Errorf("%q: %v", in, err)
		}
	}
}
