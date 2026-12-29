-- The plan retains its maximum. A confirmed price already has its own
-- occurrence_states.amount, independent of subsequent projections.
ALTER TABLE financial_events ADD COLUMN date_to TEXT
    CHECK (date_to IS NULL OR (
        kind='EXPENSE' AND recurrence_type='NONE'
        AND date_to > start_date AND date_to >= '0001-01-01'
        AND date(date_to,'+0 days') IS date_to
    ));
ALTER TABLE financial_events ADD COLUMN amount_min INTEGER
    CHECK (amount_min IS NULL OR (
        kind='EXPENSE' AND recurrence_type='NONE'
        AND typeof(amount_min)='integer' AND amount_min > 0
        AND amount_min < amount AND amount <= 9007199254740991
    ));
