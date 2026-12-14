package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah/internal/approval"
)

func TestComputerShutdownDuringBlockedWrite(t *testing.T) {
	// This peer finishes initialization, then consumes just one byte of
	// the action. net.Pipe holds the writer until the rest is read.
	client, peer := net.Pipe()
	defer peer.Close()
	defer client.Close()
	require.NoError(t, peer.SetDeadline(time.Now().Add(5*time.Second)))
	released := make(chan struct{}, 1)
	c := NewComputer(t.Context(), "thread", func(context.Context, approval.Prompt) approval.Answer { return approval.Approve }, nil)
	c.observed = observedApp{name: "Notes", access: approval.ComputerAccess{ID: "com.apple.Notes"}}
	c.launch = func() (*computerLaunch, error) {
		return &computerLaunch{
			transport: &sdk.IOTransport{Reader: client, Writer: client},
			release:   func(context.Context, string, string) error { released <- struct{}{}; return nil },
		}, nil
	}
	done := make(chan error, 1)
	go func() {
		_, err := c.Call(t.Context(), json.RawMessage(`{"action":"type","app":"Notes","text":"`+strings.Repeat("x", 8192)+`"}`))
		done <- err
	}()
	r := bufio.NewReader(peer)
	msg, err := r.ReadBytes('\n')
	require.NoError(t, err)
	var init struct{ ID json.RawMessage }
	require.NoError(t, json.Unmarshal(msg, &init))
	_, err = fmt.Fprintf(peer, `{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":"2025-11-25","capabilities":{},"serverInfo":{"name":"fixture","version":"1"}}}`+"\n", init.ID)
	require.NoError(t, err)
	msg, err = r.ReadBytes('\n')
	require.NoError(t, err)
	require.Contains(t, string(msg), "notifications/initialized")
	_, err = r.ReadByte()
	require.NoError(t, err)
	closed := make(chan error, 1)
	go func() { closed <- c.Close() }()
	select {
	case err := <-closed:
		require.Error(t, err, "a blocked plugin cannot acknowledge turn_ended")
	case <-time.After(4 * time.Second):
		t.Fatal("shutdown blocked behind the pending write")
	}
	require.Error(t, <-done)
	require.Len(t, released, 1)
}
