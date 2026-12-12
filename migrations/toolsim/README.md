# Tool database migrations

Numbered SQL files for the simulated tool's database: the ledger of applied effects, rejected requests, the key store and fences.

The rules are the same as for the runtime migrations: `NNNN_description.sql`, applied in version order, one transaction per file, never edited once applied.
