package session

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/viktordanov/uagent/core"
	"github.com/viktordanov/uah/internal/approval"
)

func TestCanceledApprovalResolution(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	s := Session{out: make(chan core.Event, 1), approvals: make(map[string]pending)}
	reply := make(chan approval.Answer, 1)
	s.onAsk(cmdAsk{ctx: ctx, id: "expired", anytime: true, prompt: approval.Prompt{ComputerUse: true}, reply: reply})
	require.IsType(t, ApprovalRequested{}, <-s.out)
	cancel()
	require.NoError(t, s.onResolve(cmdResolve{id: "expired", answer: approval.Approve}))
	require.Equal(t, approval.Decline, <-reply)
	require.Equal(t, approval.Decline, (<-s.out).(ApprovalResolved).Decision)

	// A new rule, unlike a desktop reset, withdraws a prompt as allowed.
	allowed, allow := context.WithCancelCause(t.Context())
	s.onAsk(cmdAsk{ctx: allowed, id: "rule", anytime: true, reply: reply})
	require.IsType(t, ApprovalRequested{}, <-s.out)
	allow(approval.ErrNowAllowed)
	require.NoError(t, s.onResolve(cmdResolve{id: "rule", answer: approval.Decline}))
	require.Equal(t, approval.Approve, <-reply)
	require.Equal(t, approval.Approve, (<-s.out).(ApprovalResolved).Decision)
}
