package httptransport_test

import (
	"bytes"
	"database/sql"
	"github.com/google/uuid"
	"testing"
)

func TestSyncAfterRestore(t *testing.T) {
	q := newOpQA(t, "2027-03-01")
	const path = "/operations/create"
	q.anchor(80000, "2027-03-01T01:00:00Z")
	ids := q.call("GET", "/sync/identity", nil, 200)
	if businessField[uuid.UUID](t, ids, "user_id") != q.owner {
		t.Fatal("owner")
	}
	dataset := businessField[uuid.UUID](t, ids, "dataset_id")
	command := opCreate(opPlan("2027-03-01", "EXPENSE", 5000), opFact("2027-03-01T03:00:00Z", false))
	for _, bad := range []any{nil, "", uuid.Nil.String(), "not-a-uuid"} {
		command["expected_dataset_id"] = bad
		q.call("POST", path, command, 400)
	}
	command["expected_dataset_id"] = dataset
	receipt := q.call("POST", path, command, 200)
	q.reopen()
	if !bytes.Equal(receipt["operation_id"], q.call("POST", path, command, 200)["operation_id"]) {
		t.Fatal("lost receipt")
	}
	q.balance(75000)
	db, err := sql.Open("sqlite", q.file)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.Exec("UPDATE dataset_identity SET dataset_id=?", uuid.NewString()); err != nil {
		t.Fatal(err)
	}
	opCode(t, q.call("POST", path, command, 409), "DATASET_CHANGED")
	command["command_id"] = uuid.NewString()
	opCode(t, q.call("POST", path, command, 409), "DATASET_CHANGED")
	q.balance(75000)
	q.token = ""
	q.call("GET", "/sync/identity", nil, 401)
}
