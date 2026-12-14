-- One isolated database per evaluation. Bind its entire ledger to one policy.
CREATE TABLE ai_eval_run (
 singleton boolean PRIMARY KEY DEFAULT true CHECK (singleton),
 run_id text NOT NULL CHECK (run_id <> ''),
 limit_nanorub bigint NOT NULL CHECK (limit_nanorub > 0),
 max_calls bigint NOT NULL CHECK (max_calls > 0)
);
