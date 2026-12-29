//go:build darwin || linux

package backup

import (
	"errors"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/alshatilov/dengovod/backend/internal/domain"
	store "github.com/alshatilov/dengovod/backend/internal/repository/sqlite"
	"github.com/google/uuid"
)

func TestRestoredDatabaseRejectsOldQueueEvenForStoredReceipt(t *testing.T) {
	ctx := t.Context()
	o, owner, id := fixture(t)
	source, err := store.Open(o.Database)
	must(t, err)
	now := time.Date(2027, time.June, 1, 12, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	must(t, source.CreateAnchor(ctx, domain.BalanceAnchor{ID: uuid.New(), UserID: owner, Amount: domain.Rub(50000), AnchoredAt: now.Add(-time.Hour), CreatedAt: now}))
	command := domain.OperationCommand{
		ExpectedDatasetID: id, CommandID: uuid.New(), Action: "create", FundingAware: true,
		Plan: &domain.OperationPlan{Kind: domain.EventKindExpense, Amount: domain.Rub(1234), Necessity: domain.NecessityRequired, Date: domain.DateFromTime(now)},
		Fact: &domain.OperationFact{EffectiveAt: now},
	}
	receipt, err := source.ExecuteOperation(ctx, owner, command, clock)
	must(t, err)
	replay, err := source.ExecuteOperation(ctx, owner, command, clock)
	must(t, err)
	if receipt != replay {
		t.Fatal("receipt unavailable before snapshot")
	}
	before, err := source.FinancialSnapshot(ctx, owner)
	must(t, err)
	must(t, source.Close())
	path := filepath.Join(privateDir(t), "restored.db")
	must(t, Restore(ctx, create(t, o, 1), path))
	restored, err := store.Open(path)
	must(t, err)
	defer restored.Close()
	for range 2 {
		_, err = restored.ExecuteOperation(ctx, owner, command, clock)
		var conflict *domain.DomainError
		if !errors.As(err, &conflict) || conflict.Code != "DATASET_CHANGED" {
			t.Fatal("old command not isolated", err)
		}
		command.CommandID = uuid.New()
	}
	after, err := restored.FinancialSnapshot(ctx, owner)
	must(t, err)
	if len(after.Occurrences) != 1 || !reflect.DeepEqual(before, after) {
		t.Fatal("ledger changed")
	}
}
