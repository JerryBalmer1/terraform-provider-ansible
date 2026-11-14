[Up: README](../README.md)

# schema

JSON Schema (draft 2020-12) for the public SDK in [sdk/](../sdk/). Every file here is generated from the Go types; don't edit them by hand.

| File | Describes |
|---|---|
| `event.envelope.schema.json` | The event envelope (`sdk/event.Envelope`). Its `payload` is checked against the kind's file below. |
| `event.plan.schema.json`, `event.stage.schema.json`, `event.run.schema.json`, `event.play.schema.json`, `event.task.schema.json`, `event.spawn.schema.json` | One payload per event kind (`sdk/event.*Payload`). |
| `plan.schema.json` | A plan document handed over for execution (`sdk/plan.Plan`). |

Regenerate after changing an SDK type:

```powershell
go -C sdk generate ./
```

`TestSchemaDrift` in `sdk/internal/schemagen` fails when these files and the types disagree. The Go `Validate` methods check rules a schema can't express, such as lineage consistency, references and cycles.
