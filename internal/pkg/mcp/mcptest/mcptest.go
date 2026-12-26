package mcptest

import (
	"context"
	"encoding/json"
	"io"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

type Client struct {
	*sdk.ClientSession
}

type Tool struct {
	Name        string
	InputSchema string
}

func Connect(t *testing.T, serve func(ctx context.Context, in io.Reader, out io.Writer) error) *Client {
	t.Helper()
	fromClient, toServer := io.Pipe()
	fromServer, toClient := io.Pipe()
	served := make(chan error, 1)
	go func() {
		err := serve(context.WithoutCancel(t.Context()), fromClient, toClient)
		_ = toClient.Close()
		served <- err
	}()
	client := sdk.NewClient(&sdk.Implementation{Name: "test", Version: "1"}, nil)
	session, err := client.Connect(t.Context(), &sdk.IOTransport{Reader: fromServer, Writer: toServer}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = session.Close()
		if err := <-served; err != nil {
			t.Errorf("serve: %v", err)
		}
	})
	return &Client{session}
}

func (c *Client) Call(t *testing.T, name, arguments string) string {
	t.Helper()
	res, err := c.CallTool(t.Context(), &sdk.CallToolParams{Name: name, Arguments: json.RawMessage(arguments)})
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	if len(res.Content) != 1 {
		t.Fatalf("%s: content=%v", name, res.Content)
	}
	text, ok := res.Content[0].(*sdk.TextContent)
	if !ok || res.IsError {
		t.Fatalf("%s: content=%+v isError=%v", name, res.Content[0], res.IsError)
	}
	return text.Text
}

func (c *Client) Tools(t *testing.T) []Tool {
	t.Helper()
	list, err := c.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	tools := make([]Tool, len(list.Tools))
	for i, tool := range list.Tools {
		schema, err := json.Marshal(tool.InputSchema)
		if err != nil {
			t.Fatal(err)
		}
		tools[i] = Tool{Name: tool.Name, InputSchema: string(schema)}
	}
	return tools
}
