# Runtime database migrations

Numbered SQL files for the runtime database: workflows, the journal and leases.

- Name each file `NNNN_description.sql` (lower case, digits and underscores).
- Files are applied in version order. Each one runs in its own transaction, together with the row that records it in `schema_migrations`.
- Never put `BEGIN` or `COMMIT` in a file. The runner owns the transaction; a `COMMIT` inside a file would split the file's work from the row that records it.
- Never edit a file once it has been applied anywhere; add a new one instead.
