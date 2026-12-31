package service

import (
	"context"
	"errors"
	"testing"

	"github.com/alshatilov/dengovod/backend/internal/domain"
	"github.com/alshatilov/dengovod/backend/internal/domain/repository"
	"github.com/google/uuid"
)

type changingStatementStore struct {
	repository.Store
	dataset, owner uuid.UUID
}

func (s *changingStatementStore) DatasetID(context.Context) (uuid.UUID, error) {
	return s.dataset, nil
}

func (s *changingStatementStore) FinancialSnapshot(_ context.Context, owner uuid.UUID) (domain.FinancialSnapshot, error) {
	s.owner = owner
	s.dataset = uuid.New()
	return domain.FinancialSnapshot{}, nil
}

func TestStatementRejectsDatasetChangeDuringRead(t *testing.T) {
	s := &changingStatementStore{dataset: uuid.New()}
	owner := uuid.New()
	p, err := New(s).PreviewStatement(t.Context(), owner, "date,amount,description\n2026-07-01,1,Example")
	var conflict *domain.DomainError
	if !errors.As(err, &conflict) || conflict.Code != "DATASET_CHANGED" || !errors.Is(err, domain.ErrConflict) || s.owner != owner || len(p.Rows) != 0 {
		t.Fatalf("mixed dataset or owner: %v", err)
	}
}
