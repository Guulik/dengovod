package httptransport_test

import (
	"maps"
	"testing"

	"github.com/alshatilov/dengovod/backend/internal/domain"
	"github.com/google/uuid"
)

const (
	july9   = "2026-07-09"
	july10  = "2026-07-10"
	july11  = "2026-07-11"
	july12  = "2026-07-12"
	july13  = "2026-07-13"
	july14  = "2026-07-14"
	morning = "T08:00:00Z"
	noon    = "T12:00:00Z"
)

func TestStandaloneAdjacentPlans(t *testing.T) {
	q := newOpQA(t, july11)
	q.setup(1_000_000, july9+morning, 0, july11)
	cmd := opCreate(opPlan(july10, "EXPENSE", 150_000), nil)
	first := q.send("create", cmd)
	second := q.send("create", opCreate(opPlan(july11, "EXPENSE", 150_000), nil))
	q.reopen()
	before := q.counts()
	q.repeat("create", cmd, first)
	q.unchanged(before)
	original := q.one(july10, "PLANNED", 150_000)
	if first.ID != original.ID || first.ID == second.ID || second.Version != original.Version {
		t.Fatal("unexpected creation identity or version")
	}
	q.send("edit", original.edit(opPlan(july10, "EXPENSE", 160_001)))
	updated := q.one(july10, "PLANNED", 160_001)
	before = q.counts()
	q.reject("delete", original.command(), 409)
	q.unchanged(before)
	q.send("delete", updated.command())
	q.day(july10, 0)
	if got := q.one(july11, "PLANNED", 150_000); got.ID != second.ID {
		t.Fatal("deleted the neighbor")
	}
	q.totals(1_000_000, 850_000)
}

func TestStandaloneConfirmMovedPlan(t *testing.T) {
	q := newOpQA(t, july10)
	q.setup(1_000_000, july10+morning, 0, july11)
	q.send("create", opCreate(opPlan(july11, "EXPENSE", 60_000), nil))
	future := q.one(july11, "PLANNED", 60_000)
	before := q.counts()
	q.reject("confirm", future.confirm(july10+noon), 409)
	q.reject("create", opCreate(opPlan(july11, "EXPENSE", 1), opFact(july10+noon, false)), 400)
	q.reject("create", opCreate(opPlan(july10, "EXPENSE", 1), opFact(july10+"T12:00:00.000000001Z", false)), 400)
	q.unchanged(before)
	q.send("edit", future.edit(opPlan(july10, "EXPENSE", 65_000)))
	q.send("create", opCreate(opPlan(july11, "EXPENSE", 20_000), nil))
	moved := q.one(july10, "PLANNED", 65_000)
	if moved.ID != future.ID || moved.Scheduled != july10 || moved.Original != july11 {
		t.Fatal("move changed original key")
	}
	before = q.counts()
	q.reject("confirm", moved.confirm(july10+"T12:00:00.000000001Z"), 400)
	q.unchanged(before)
	confirm := moved.confirm(july10 + noon)
	paid := q.send("confirm", confirm)
	q.repeat("confirm", confirm, paid)
	q.totals(935_000, 915_000)
	q.one(july11, "PLANNED", 20_000)
	row := q.one(july10, "CONFIRMED", 65_000)
	if !*row.Available || row.Scheduled != july10 || row.ID != future.ID {
		t.Fatal("fact lost moved schedule")
	}
	if !q.send("unconfirm", row.command()).Restored {
		t.Fatal("moved plan not restored")
	}
	q.balance(1_000_000)
	q.evening(july10, 1, 935_000)
	q.one(july10, "PLANNED", 65_000)
	q.one(july11, "PLANNED", 20_000)
}

func TestStandaloneCorrectPaidDate(t *testing.T) {
	q := newOpQA(t, july11)
	q.setup(1_000_000, july9+morning, 0, july11)
	cats, err := q.store.ListCategories(t.Context(), q.owner)
	if err != nil {
		t.Fatal(err)
	}
	var category string
	for _, c := range cats {
		if c.Name == "Транспорт" {
			category = c.ID.String()
		}
	}
	if category == "" {
		t.Fatal("missing transport category")
	}
	plan := opPlan(july10, "EXPENSE", 60_000)
	plan["category_id"], plan["comment"] = category, "Билеты"
	q.send("create", opCreate(plan, nil))
	stale := q.one(july10, "PLANNED", 60_000)
	q.send("confirm", stale.confirm(july10+noon))
	paid := q.one(july10, "CONFIRMED", 60_000)
	previous := q.counts()
	q.reject("edit", stale.edit(opPlan(july11, "EXPENSE", 65_000)), 409)
	q.reject("edit", paid.edit(opPlan(july11, "EXPENSE", 60_000)), 409)
	q.reject("edit", paid.edit(opPlan(july10, "EXPENSE", 65_000)), 409)
	q.unchanged(previous)
	q.balance(940_000)
	q.one(july10, "CONFIRMED", 60_000)
	undo := paid.command()
	receipt := q.send("unconfirm", undo)
	restored := q.one(july10, "PLANNED", 60_000)
	if !receipt.Restored || restored.Category != category || restored.Comment != "Билеты" || restored.Necessity != "REQUIRED" || restored.Kind != "EXPENSE" {
		t.Fatal("restored plan lost its fields")
	}
	q.balance(1_000_000)
	plan["date"] = july11
	q.send("edit", restored.edit(plan))
	q.day(july10, 0)
	q.balance(1_000_000)
	q.evening(july11, 1, 940_000)
	next := q.one(july11, "PLANNED", 60_000)
	q.send("confirm", next.confirm(july11+noon))
	q.reopen()
	previous = q.counts()
	q.repeat("unconfirm", undo, receipt)
	q.reject("unconfirm", paid.command(), 409)
	q.unchanged(previous)
	q.evening(july10, 0, 1_000_000)
	q.totals(940_000, 940_000)
	final := q.one(july11, "CONFIRMED", 60_000)
	if final.ID != paid.ID || final.Scheduled != july11 || final.Category != category || final.Comment != "Билеты" {
		t.Fatal("wrong payment after replay")
	}
}

func TestStandaloneDelete(t *testing.T) {
	for _, tc := range []struct {
		name, kind, planned, executed string
		before, projected             int64
	}{
		{"required plan", "EXPENSE", july12, "", 1_000_000, 850_000},
		{"paid expense", "EXPENSE", july11, july11, 850_000, 850_000},
		{"income executed later", "INCOME", july10, july11, 1_870_000, 1_870_000},
	} {
		t.Run(tc.name, func(t *testing.T) {
			q := newOpQA(t, july11)
			n := int64(150_000)
			if tc.kind == "INCOME" {
				n = 870_000
			}
			day, status := tc.planned, "PLANNED"
			var fact opBody
			if tc.executed != "" {
				day, status = tc.executed, "CONFIRMED"
				fact = opFact(tc.executed+noon, false)
			}
			q.setup(1_000_000, july9+morning, 0, day)
			create := opCreate(opPlan(tc.planned, tc.kind, n), fact)
			created := q.send("create", create)
			row := q.one(day, status, n)
			if row.ID != created.ID || row.Scheduled != tc.planned {
				t.Fatal("lost planned date")
			}
			q.totals(tc.before, tc.projected)
			q.evening(day, 1, tc.projected)
			cmd := row.command()
			deleted := q.send("delete", cmd)
			q.reopen()
			before := q.counts()
			q.repeat("delete", cmd, deleted)
			q.repeat("create", create, created)
			q.reject("restore", cmd, 409)
			q.unchanged(before)
			q.totals(1_000_000, 1_000_000)
			q.evening(day, 0, 1_000_000)
			if day != tc.planned {
				q.day(tc.planned, 0)
			}
			if before.states != 0 {
				t.Fatal("deletion left a state or a compensating fact")
			}
		})
	}
}

func TestStandaloneDeleteBeforeAnchor(t *testing.T) {
	q := newOpQA(t, july11)
	q.setup(1_000_000, july9+morning, 0, july11)
	q.send("create", opCreate(opPlan(july9, "EXPENSE", 150_000), opFact(july9+noon, false)))
	q.anchor(2_000_000, july10+morning)
	q.send("create", opCreate(opPlan(july11, "INCOME", 300_000), opFact(july11+noon, false)))
	q.evening(july9, 1, 850_000)
	q.balance(2_300_000)
	q.send("delete", q.one(july9, "CONFIRMED", 150_000).command())
	q.evening(july9, 0, 1_000_000)
	q.evening(july10, 0, 2_000_000)
	q.totals(2_300_000, 2_300_000)
}

func TestStandaloneDeleteAtAnchorTime(t *testing.T) {
	q := newOpQA(t, july11)
	at := july11 + noon
	before := q.send("create", opCreate(opPlan(july11, "INCOME", 10_000), opFact(at, false)))
	q.anchor(100_000, at)
	after := q.send("create", opCreate(opPlan(july11, "INCOME", 20_000), opFact(at, false)))
	q.balance(120_000)
	rows, _ := q.day(july11, 2)
	for _, row := range rows {
		if row.ID == before.ID {
			q.send("delete", row.command())
		}
	}
	q.balance(120_000)
	left := q.one(july11, "CONFIRMED", 20_000)
	if left.ID != after.ID {
		t.Fatal("wrong equal-time fact removed")
	}
	q.send("delete", left.command())
	q.balance(100_000)
	q.day(july11, 0)
}

func TestStandaloneDeleteDailyExpense(t *testing.T) {
	const d = "2026-11-16"
	for _, tc := range []struct {
		name   string
		amount int64
		marked bool
		before int64
	}{
		{"below daily cost", 20_000, true, 1_860_000},
		{"above daily cost", 200_000, true, 1_800_000},
		{"unmarked", 200_000, false, 1_660_000},
	} {
		t.Run(tc.name, func(t *testing.T) {
			q := newOpQA(t, d)
			q.setup(2_000_000, d+morning, 140_000, "2026-11-17")
			q.send("create", opCreate(opPlan(d, "EXPENSE", tc.amount), opFact(d+noon, tc.marked)))
			q.at("2026-11-16T21:00:00Z")
			row := q.one(d, "CONFIRMED", tc.amount)
			if row.Marked != tc.marked {
				t.Fatal("daily cost flag changed")
			}
			q.evening(d, 1, tc.before)
			q.totals(tc.before, tc.before-140_000)
			q.send("delete", row.command())
			_, day := q.day(d, 0)
			businessMoney(t, day, "day_cost", 140_000)
			businessMoney(t, day, "expected_balance", 1_860_000)
			q.totals(1_860_000, 1_720_000)
			if q.counts().states != 0 {
				t.Fatal("automatic estimate became a fact")
			}
		})
	}
}

func TestStandaloneDeleteMarkedBeforeIntradayAnchor(t *testing.T) {
	const d = "2026-11-16"
	q := newOpQA(t, d)
	q.setup(2_000_000, d+morning, 140_000, d)
	q.send("create", opCreate(opPlan(d, "EXPENSE", 20_000), opFact(d+"T09:00:00Z", true)))
	q.anchor(1_500_000, d+noon)
	q.totals(1_500_000, 1_380_000)
	q.evening(d, 1, 1_380_000)
	q.send("delete", q.one(d, "CONFIRMED", 20_000).command())
	q.totals(1_500_000, 1_360_000)
	q.evening(d, 0, 1_360_000)
	q.at(d + "T21:00:00Z")
	q.balance(1_360_000)
}

func TestStandaloneDeleteOverflow(t *testing.T) {
	for _, scenario := range []string{"income after expense", "completed day reserve"} {
		t.Run(scenario, func(t *testing.T) {
			q := newOpQA(t, july10)
			const max = domain.MaxMoney
			var target opEntry
			var balance int64
			if scenario == "income after expense" {
				q.setup(max, july10+morning, 0, july10)
				first := q.send("create", opCreate(opPlan(july10, "EXPENSE", 1), opFact(july10+noon, false)))
				q.send("create", opCreate(opPlan(july10, "INCOME", 1), opFact(july10+noon, false)))
				rows, _ := q.day(july10, 2)
				for _, row := range rows {
					if row.ID == first.ID {
						target = row
					}
				}
				balance = max
			} else {
				q.setup(0, july10+morning, 1, july11)
				q.send("create", opCreate(opPlan(july10, "INCOME", 1), opFact(july10+noon, false)))
				q.at(july11 + noon)
				q.send("create", opCreate(opPlan(july11, "EXPENSE", max), opFact(july11+noon, true)))
				target = q.one(july10, "CONFIRMED", 1)
				balance = -max
			}
			q.totals(balance, balance)
			before := q.counts()
			cmd := target.command()
			for range 2 {
				opCode(t, q.reject("delete", cmd, 409), "CALCULATION_OVERFLOW")
				q.unchanged(before)
				q.reopen()
			}
			q.unchanged(before)
			q.totals(balance, balance)
			if balance == max {
				q.day(july10, 2)
			} else {
				q.one(july10, "CONFIRMED", 1)
				q.one(july11, "CONFIRMED", max)
			}
		})
	}
}

func TestStandaloneOldRuleUnbounded(t *testing.T) {
	q := newOpQA(t, july11)
	q.setup(1_000_000, july9+morning, 0, july12)
	e := q.oldRule(domain.EventKindExpense, 10_000, july10, "")
	q.oldStatus(e, july10, domain.OccurrenceConfirmed)
	q.oldStatus(e, july11, domain.OccurrenceConfirmed)
	q.oldStatus(e, july13, domain.OccurrenceCancelled)
	q.reopen()
	before := q.counts()
	if before.events != 1 || before.states != 3 || before.exceptions != 0 {
		t.Fatalf("expanded source: %+v", before)
	}
	const far = "2031-07-10"
	for range 2 {
		q.one(july10, "CONFIRMED", 10_000)
		q.one(july11, "CONFIRMED", 10_000)
		q.one(july12, "PLANNED", 10_000)
		q.one(july13, "CANCELLED", 10_000)
		q.one(july14, "PLANNED", 10_000)
		r := q.one(far, "PLANNED", 10_000)
		if r.ID != e.ID.String()+":"+far {
			t.Fatal("far date lost its source")
		}
		q.totals(980_000, 970_000)
		q.unchanged(before)
	}
	q.send("delete", q.one(far, "PLANNED", 10_000).command())
	q.reopen()
	q.day(far, 0)
	q.one("2031-07-11", "PLANNED", 10_000)
	cancelled := q.one(july13, "CANCELLED", 10_000)
	q.send("restore", cancelled.command())
	q.send("cancel", q.one(july13, "PLANNED", 10_000).command())
	q.send("delete", q.one(july13, "CANCELLED", 10_000).command())
	q.day(july13, 0)
	q.one(july14, "PLANNED", 10_000)
}

func TestStandaloneMoveOntoExistingDate(t *testing.T) {
	q := newOpQA(t, july11)
	q.setup(1_000_000, july9+morning, 0, july13)
	e := q.oldRule(domain.EventKindExpense, 60_000, july10, july13)
	q.oldStatus(e, july10, domain.OccurrenceConfirmed)
	q.oldStatus(e, july11, domain.OccurrenceConfirmed)
	q.reopen()
	q.totals(880_000, 760_000)
	original := q.one(july12, "PLANNED", 60_000)
	neighbor := q.one(july13, "PLANNED", 60_000)
	edit := original.edit(opPlan(july13, "EXPENSE", 65_000))
	changed := q.send("edit", edit)
	q.day(july12, 0)
	rows, _ := q.day(july13, 2)
	var moved opEntry
	for _, r := range rows {
		switch r.ID {
		case original.ID:
			if r.Amount.Amount != 65_000 || r.Scheduled != july13 || r.Original != july12 || r.Status != "PLANNED" {
				t.Fatal("wrong moved plan")
			}
			moved = r
		case neighbor.ID:
			if r.Amount.Amount != 60_000 || r.Status != "PLANNED" {
				t.Fatal("neighbor changed")
			}
		default:
			t.Fatal("unexpected operation on occupied date")
		}
	}
	if moved.ID == "" || rows[0].ID == rows[1].ID {
		t.Fatal("plans were not kept separate")
	}
	q.totals(880_000, 755_000)
	del := moved.command()
	receipt := q.send("delete", del)
	q.reopen()
	before := q.counts()
	q.repeat("edit", edit, changed)
	q.repeat("delete", del, receipt)
	q.unchanged(before)
	q.one(july10, "CONFIRMED", 60_000)
	q.one(july11, "CONFIRMED", 60_000)
	q.day(july12, 0)
	if q.one(july13, "PLANNED", 60_000).ID != neighbor.ID {
		t.Fatal("lost original neighbor")
	}
	q.day(july14, 0)
	q.totals(880_000, 820_000)
}

func TestStandaloneOldFacts(t *testing.T) {
	t.Run("delete exactly one", func(t *testing.T) {
		q := newOpQA(t, july11)
		q.setup(1_000_000, july9+morning, 0, july11)
		e := q.oldRule(domain.EventKindExpense, 50_000, july10, july11)
		q.oldStatus(e, july10, domain.OccurrenceConfirmed)
		q.oldStatus(e, july11, domain.OccurrenceConfirmed)
		q.reopen()
		q.balance(900_000)
		cmd := q.one(july10, "CONFIRMED", 50_000).command()
		r := q.send("delete", cmd)
		q.reopen()
		q.repeat("delete", cmd, r)
		q.day(july10, 0)
		q.one(july11, "CONFIRMED", 50_000)
		q.totals(950_000, 950_000)
	})

	t.Run("undo after old series deletion", func(t *testing.T) {
		q := newOpQA(t, july11)
		q.setup(1_000_000, july9+morning, 0, july12)
		e := q.oldRule(domain.EventKindExpense, 60_000, july10, "")
		q.oldStatus(e, july10, domain.OccurrenceConfirmed)
		if err := q.store.DeleteEvent(t.Context(), q.owner, e.ID); err != nil {
			t.Fatal(err)
		}
		q.reopen()
		q.balance(940_000)
		orphan := q.one(july10, "CONFIRMED", 60_000)
		if *orphan.Available {
			t.Fatal("deleted rule offered a plan")
		}
		cmd := orphan.command()
		receipt := q.send("unconfirm", cmd)
		if receipt.Restored {
			t.Fatal("revived deleted series")
		}
		q.reopen()
		q.repeat("unconfirm", cmd, receipt)
		q.totals(1_000_000, 1_000_000)
		for _, date := range []string{july10, july11, july12, "2031-07-10"} {
			q.day(date, 0)
		}
	})

	t.Run("old rule changed after payment", func(t *testing.T) {
		q := newOpQA(t, july11)
		q.setup(1_000_000, july9+morning, 0, july12)
		date, err := domain.ParseDate(july11)
		if err != nil {
			t.Fatal(err)
		}
		e := domain.FinancialEvent{ID: uuid.New(), UserID: q.owner, Kind: domain.EventKindIncome, Amount: domain.Rub(870_000), Necessity: domain.NecessityRequired, Comment: "paid", CreatedAt: q.now, UpdatedAt: q.now,
			Recurrence: domain.RecurrenceRule{Type: domain.RecurrenceMonthlyOnDay, StartDate: date, DayOfMonth: new(11)}}
		if err := q.store.CreateEvent(t.Context(), e); err != nil {
			t.Fatal(err)
		}
		q.oldStatus(e, july11, domain.OccurrenceConfirmed)
		q.oldStatus(e, "2026-08-11", domain.OccurrenceCancelled)
		e.Recurrence.StartDate = date.AddDays(1)
		e.Recurrence.DayOfMonth = new(12)
		e.Amount = domain.Rub(990_000)
		e.Comment = "new rule"
		if err := q.store.UpdateEvent(t.Context(), e); err != nil {
			t.Fatal(err)
		}
		for range 2 {
			q.reopen()
			paid := q.one(july11, "CONFIRMED", 870_000)
			if *paid.Available || paid.Comment != "paid" || !paid.Effective.Equal(q.now) {
				t.Fatal("historical payment followed changed rule")
			}
			q.one(july12, "PLANNED", 990_000)
			q.balance(1_870_000)
		}
		cancelled := q.one("2026-08-11", "CANCELLED", 870_000)
		if *cancelled.Available {
			t.Fatal("cancellation offered an absent plan")
		}
		before := q.counts()
		q.reject("restore", cancelled.command(), 409)
		q.unchanged(before)
		undo := q.one(july11, "CONFIRMED", 870_000).command()
		r := q.send("unconfirm", undo)
		if r.Restored {
			t.Fatal("undo revived a date removed from the rule")
		}
		q.repeat("unconfirm", undo, r)
		q.day(july11, 0)
		q.one(july12, "PLANNED", 990_000)
		q.balance(1_000_000)
	})
}

func TestStandaloneRejectOldClient(t *testing.T) {
	q := newOpQA(t, july11)
	q.setup(1_000_000, july9+morning, 0, july12)
	e := q.oldRule(domain.EventKindIncome, 50_000, july10, july12)
	q.oldStatus(e, july10, domain.OccurrenceConfirmed)
	q.oldStatus(e, july11, domain.OccurrenceConfirmed)
	before := q.counts()
	for range 2 {
		opCode(t, q.call("DELETE", "/events/"+e.ID.String(), nil, 409), "CLIENT_UPDATE_REQUIRED")
	}
	q.reopen()
	q.unchanged(before)
	q.one(july10, "CONFIRMED", 50_000)
	q.one(july11, "CONFIRMED", 50_000)
	q.one(july12, "PLANNED", 50_000)
	q.balance(1_100_000)
}

func TestStandaloneOldClientAfterEdit(t *testing.T) {
	q := newOpQA(t, july10)
	q.setup(1_000_000, july9+morning, 0, july11)
	e := q.oldRule(domain.EventKindExpense, 60_000, july10, july11)
	q.send("edit", q.one(july10, "PLANNED", 60_000).edit(opPlan(july10, "EXPENSE", 65_000)))
	before := q.counts()
	path := "/events/" + e.ID.String()
	old := businessEvent(60_000, july10)
	old["recurrence"] = opBody{"type": "EVERY_N_DAYS", "interval_days": 1, "start_date": july10, "until_date": july11}
	opCode(t, q.call("POST", "/events", old, 409), "CLIENT_UPDATE_REQUIRED")
	opCode(t, q.call("PUT", path, old, 409), "CLIENT_UPDATE_REQUIRED")
	opCode(t, q.call("PUT", path+"/occurrences/"+july10, opBody{"status": "CONFIRMED"}, 409), "CLIENT_UPDATE_REQUIRED")
	q.unchanged(before)
	q.one(july10, "PLANNED", 65_000)
	q.one(july11, "PLANNED", 60_000)
	q.totals(1_000_000, 875_000)
}

func TestStandaloneOldReadsAfterMove(t *testing.T) {
	q := newOpQA(t, july11)
	e := q.oldRule(domain.EventKindExpense, 50_000, july10, july10)
	q.send("edit", q.one(july10, "PLANNED", 50_000).edit(opPlan(july11, "EXPENSE", 60_000)))
	before := q.counts()
	for _, path := range []string{"/events", "/events/" + e.ID.String()} {
		opCode(t, q.call("GET", path, nil, 409), "CLIENT_UPDATE_REQUIRED")
	}
	q.unchanged(before)
	q.day(july10, 0)
	q.one(july11, "PLANNED", 60_000)
}

func TestStandaloneOwnershipAndCommandScope(t *testing.T) {
	a := newOpQA(t, july11)
	b := &opQA{t: t, file: a.file, now: a.now}
	b.open("other")
	a.setup(1_000_000, july11+morning, 0, july11)
	b.setup(5_000, july11+morning, 0, july11)
	cmd := opCreate(opPlan(july11, "EXPENSE", 123_456), opFact(july11+noon, false))
	receipt := a.send("create", cmd)
	row := a.one(july11, "CONFIRMED", 123_456)
	left, right := a.counts(), b.counts()
	b.day(july11, 0)
	for _, action := range []string{"delete", "unconfirm"} {
		b.reject(action, row.command(), 404)
	}
	b.reject("edit", row.edit(opPlan(july10, "EXPENSE", 1)), 404)
	anon := *a
	anon.token = ""
	anon.reject("delete", row.command(), 401)
	changed := maps.Clone(cmd)
	changed["plan"] = opPlan(july11, "EXPENSE", 1)
	a.reject("create", changed, 409)
	a.unchanged(left)
	b.unchanged(right)
	a.totals(876_544, 876_544)
	b.totals(5_000, 5_000)
	// Command IDs are scoped to the authenticated owner.
	if b.send("create", changed).ID == receipt.ID {
		t.Fatal("second owner received the first owner's receipt")
	}
	b.totals(4_999, 4_999)
	a.repeat("create", cmd, receipt)
	a.one(july11, "CONFIRMED", 123_456)
	a.totals(876_544, 876_544)
}

func TestStandaloneConcurrentWriters(t *testing.T) {
	for _, same := range []bool{true, false} {
		name := "different commands"
		if same {
			name = "same command"
		}
		t.Run(name, func(t *testing.T) {
			q := newOpQA(t, july11)
			q.setup(1_000_000, july11+morning, 0, july11)
			q.send("create", opCreate(opPlan(july11, "EXPENSE", 60_000), nil))
			peer := &opQA{t: t, file: q.file, now: q.now}
			peer.open("owner")
			row := q.one(july11, "PLANNED", 60_000)
			left := row.confirm(july11 + noon)
			right := left
			if !same {
				right = row.confirm(july11 + noon)
			}
			before := q.counts()
			type reply struct {
				code int
				body string
			}
			gate := make(chan struct{})
			replies := make(chan reply, 2)
			send := func(c *opQA, cmd opBody) {
				<-gate
				w := c.request("POST", "/operations/confirm", cmd)
				replies <- reply{w.Code, w.Body.String()}
			}
			go send(q, left)
			go send(peer, right)
			close(gate)
			a, b := <-replies, <-replies
			if a.code != 200 {
				a, b = b, a
			}
			if a.code != 200 || (same && a != b) || (!same && b.code != 409) {
				t.Fatalf("unexpected concurrent responses: %d, %d", a.code, b.code)
			}
			got := q.counts()
			if got.commands != before.commands+1 || got.states != 1 || got.sequence != before.sequence+1 {
				t.Fatalf("expected one posting: %+v -> %+v", before, got)
			}
			peer.one(july11, "CONFIRMED", 60_000)
			q.totals(940_000, 940_000)
		})
	}
}

func TestStandaloneNextIncomeAfterExceptions(t *testing.T) {
	q := newOpQA(t, july10)
	q.anchor(1_000_000, july10+morning)
	q.call("PUT", "/settings", opBody{"base_day_cost": opMoney(0), "horizon_policy": "NEXT_INCOME"}, 200)
	q.oldRule(domain.EventKindIncome, 500_000, july11, july13)
	horizon := func(want string) {
		t.Helper()
		got := businessField[string](t, q.call("GET", "/forecast", nil, 200), "horizon_date")
		if got != want {
			t.Fatalf("next income %s, want %s", got, want)
		}
	}
	horizon(july11)
	q.send("edit", q.one(july11, "PLANNED", 500_000).edit(opPlan(july14, "INCOME", 510_000)))
	horizon(july12)
	q.send("cancel", q.one(july12, "PLANNED", 500_000).command())
	horizon(july13)
	q.send("delete", q.one(july13, "PLANNED", 500_000).command())
	horizon(july14)
	shifted := q.one(july14, "PLANNED", 510_000)
	q.send("edit", shifted.edit(opPlan(july11, "INCOME", 520_000)))
	horizon(july11)
	q.day(july14, 0)
	if q.one(july11, "PLANNED", 520_000).ID != shifted.ID || q.counts().exceptions != 2 {
		t.Fatal("second edit changed key or created a chain")
	}
}

func TestStandaloneAtomicCreate(t *testing.T) {
	q := newOpQA(t, july11)
	q.setup(domain.MaxMoney, july11+morning, 0, july11)
	cmd := opCreate(opPlan(july11, "INCOME", 1), opFact(july11+noon, false))
	before := q.counts()
	opCode(t, q.reject("create", cmd, 409), "CALCULATION_OVERFLOW")
	q.day(july11, 0)
	q.unchanged(before)
	q.anchor(domain.MaxMoney-1, july11+morning)
	receipt := q.send("create", cmd)
	q.repeat("create", cmd, receipt)
	q.one(july11, "CONFIRMED", 1)
	q.balance(domain.MaxMoney)
}
