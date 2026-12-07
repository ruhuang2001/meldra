# Durable execution and recovery

SQLite cannot commit a filesystem edit or a child's work in the same transaction as its outcome. After a crash, missing evidence therefore means *unknown*, not *safe to retry*: a recorded PID is not ownership, and even a failed save may have replaced the snapshot before the directory sync failed. Inspection grants no right to execute; recovery needs fresh ownership of the same directory, however its path is spelled.

A Run that stopped normally is not proof the task succeeded, any more than a repeated failure is proof a step was wasteful. Reviewers attach judgment to the exact recorded step rather than rewriting history or feeding that judgment back to the model.

[Task storage and recovery](https://github.com/ruhuang2001/meldra/blob/main/engineering/task-records.md) · [Save-failure recovery test](https://github.com/ruhuang2001/meldra/blob/34bc9fd98fe68d0a7e0c9bd87f5e0ecaeadcff55/internal/app/session_persistence_test.go#L19) · [Unabridged record](https://github.com/ruhuang2001/meldra/blob/34bc9fd98fe68d0a7e0c9bd87f5e0ecaeadcff55/docs/adr/0007-durable-execution.md)
