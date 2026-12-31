// Package statement prepares ordinary operation commands without posting them.
package statement

import (
	"context"
	"fmt"
	"io"
	"time"

	"github.com/alshatilov/dengovod/backend/internal/domain"
	"github.com/google/uuid"
)

type Result struct {
	DatasetID  uuid.UUID
	AnchorDate domain.CalendarDate
	Rows       []Row
}

type Row struct {
	Line              int
	PossibleDuplicate bool
	Error             string
	Command           *domain.OperationCommand
}

type match struct {
	day    domain.CalendarDate
	kind   domain.EventKind
	amount int64
}

func (e entry) command(owner, dataset uuid.UUID) *domain.OperationCommand {
	// The variable-length description comes last. The key is independent of
	// row order, file formatting, and any later change to the anchor.
	key := fmt.Sprintf("statement/v1/%s/%s/%d/%s", dataset, e.at.Format(time.RFC3339), e.amount, e.comment)
	kind, amount := domain.EventKindIncome, e.amount
	if amount < 0 {
		kind, amount = domain.EventKindExpense, -amount
	}
	return &domain.OperationCommand{
		CommandID: uuid.NewSHA1(owner, []byte(key)), ExpectedDatasetID: dataset, Action: "create", FundingAware: true,
		Plan: &domain.OperationPlan{Date: domain.DateFromTime(e.at), Kind: kind, Necessity: domain.NecessityRequired, Amount: domain.Rub(amount), Comment: e.comment},
		Fact: &domain.OperationFact{EffectiveAt: e.at},
	}
}

func Preview(ctx context.Context, text string, owner, dataset uuid.UUID, snapshot domain.FinancialSnapshot, now time.Time) (Result, error) {
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	reader, fields, err := openCSV(text)
	if err != nil {
		return Result{}, err
	}
	result := Result{DatasetID: dataset}
	for _, a := range snapshot.Anchors {
		date := domain.DateFromTime(a.AnchoredAt)
		if !a.AnchoredAt.After(now) && result.AnchorDate.Before(date) {
			result.AnchorDate = date
		}
	}
	if result.AnchorDate == (domain.CalendarDate{}) {
		return Result{}, domain.ErrAnchorRequired
	}
	posted := make(map[match]bool)
	for _, facts := range [][]domain.EventOccurrence{snapshot.Occurrences, snapshot.LegacyFacts} {
		for _, o := range facts {
			if o.Status == domain.OccurrenceConfirmed && o.EffectiveAt != nil && !o.EffectiveAt.After(now) {
				posted[match{domain.DateFromTime(*o.EffectiveAt), o.Kind, o.Amount.Amount}] = true
			}
		}
	}
	seen := make(map[uuid.UUID]int)
	for {
		if err := ctx.Err(); err != nil {
			return Result{}, err
		}
		record, err := reader.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			return Result{}, domain.Validation("csv", "Нарушена структура CSV. Проверьте кавычки и разделители.")
		}
		if len(result.Rows) >= 1000 {
			return Result{}, domain.Validation("csv", "Допускается не больше 1000 записей")
		}
		line, _ := reader.FieldPos(0)
		e, msg := fields.parse(record, result.AnchorDate)
		row := Row{Line: line, Error: msg}
		if msg == "" {
			cmd := e.command(owner, dataset)
			row.Command = cmd
			row.PossibleDuplicate = posted[match{cmd.Plan.Date, cmd.Plan.Kind, cmd.Plan.Amount.Amount}]
			if prev, ok := seen[cmd.CommandID]; ok {
				result.Rows[prev].PossibleDuplicate = true
				row.PossibleDuplicate = true
			}
			seen[cmd.CommandID] = len(result.Rows)
		}
		result.Rows = append(result.Rows, row)
	}
	if len(result.Rows) == 0 {
		return Result{}, domain.Validation("csv", "Нет строк с операциями")
	}
	return result, nil
}
