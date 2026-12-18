-- +goose Up
-- How far a mission is to go, beside what it is to do (acceptance, 00019):
--   budget_minutes: how much time the work is worth. The team is told, and is
--     reminded to wrap up when it is spent: fixed time, variable scope, the
--     way Shape Up sets an appetite instead of an estimate. 0 = the
--     platform's run limit.
--   acceptance_by: who wrote the acceptance criteria. user = the user's own
--     words; commander = drafted by the Commander and confirmed by the user
--     before dispatch; team = the team set its own because the mission came
--     without (Scrum: with no organisational Definition of Done, the team
--     must create one); '' = none, or before this column.
ALTER TABLE missions
    ADD COLUMN budget_minutes integer NOT NULL DEFAULT 0 CHECK (budget_minutes >= 0),
    ADD COLUMN acceptance_by  text NOT NULL DEFAULT '' CHECK (acceptance_by IN ('', 'user', 'commander', 'team'));

-- +goose Down
ALTER TABLE missions DROP COLUMN acceptance_by, DROP COLUMN budget_minutes;
