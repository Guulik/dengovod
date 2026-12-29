package sqlite

import (
	"context"
	"github.com/alshatilov/dengovod/backend/internal/domain/savings"
	"github.com/google/uuid"
	"reflect"
	"testing"
	"time"
)

func TestAgentDisconnectAtFinalCheck(t *testing.T) {
	db, u := ledgerStore(t)
	ledgerAnchor(t, db, u, 10000, ledgerNow.Add(-time.Hour))
	goal := storeSavingsGoal(t, db, u.ID, "reserve")
	g := agentGuard(t, db, u.ID)
	g.Preview = false
	c := savings.Command{Kind: savings.KindAllocate, ID: uuid.New(), ExpectedVersion: g.ExpectedVersion, Lines: []savings.Line{{GoalID: goal, Amount: 3456}}}
	before := agentRows(t, db)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	n := 0
	_, err := db.AgentSavings(ctx, u.ID, c, g, func() time.Time {
		n++
		if n == 2 {
			cancel()
		} // Last expiry check, after the ledger effects and receipt are staged.
		return ledgerNow
	})
	if err == nil || n != 2 || !reflect.DeepEqual(before, agentRows(t, db)) {
		t.Fatal("cancellation must roll back every effect and the receipt", err, n)
	}
	result, err := db.AgentSavings(t.Context(), u.ID, c, g, operationNow)
	if err != nil || result.Replay || *result.After.Free != 6544 || result.After.InGoals != 3456 {
		t.Fatal("safe retry failed", err)
	}
}
