# Provider v2 process-local private-input source

`internal/privateinputsv2` supplies process-local values to the Provider's Host
v2 WorkerVersion and Container Apply and accepted-Operation continuation
paths. It is an internal helper. Container 0.2.0 planning and refresh do not
load this source. WorkerVersion 0.5.0 refresh can supply the original map
to its accepted Operation in `waiting_input`.
WorkerVersion 0.5.0 reads `TAKOFORM_V2_PRIVATE_INPUTS_JSON`. Container 0.2.0
reads the separate `TAKOFORM_V2_CONTAINER_PRIVATE_INPUTS_JSON`. After spec
validation, WorkerVersion selects one exact Host `space` and resource `name`:

```json
{
  "production": {
    "worker-version": {
      "API_TOKEN": "replace-with-runtime-value"
    }
  }
}
```

For Container, put the exact configured `host_api_root` and `store_id` outside
the Space and name. The store ID scopes local selection.

```json
{
  "https://host.example/apis/forms.takoform.com/v2": {
    "private-store-scope": {
      "production": {
        "container": {
          "API_TOKEN": "replace-with-runtime-value"
        }
      }
    }
  }
}
```

The selected keys must equal the expected `requiredSensitiveVars` names.
Fresh Create and accepted `waiting_input` require the full map. On Update,
an absent map preserves the values for names still declared by Container.
An added Container name requires the full new map. A present malformed or
mismatched map is refused.
The helper returns only selected values and writes, logs, persists,
or hashes none of them; it keeps no package-global copy. The source is bounded
to 1 MiB. Each value is limited to 1..32768 UTF-8 bytes with no NUL by the
shared [runtime-input value validator](https://github.com/tako0614/terraform-provider-takoform/blob/main/internal/provider/v3_runtime_inputs.go);
WorkerVersion 0.5.0 independently requires nonempty strings. Container's
dedicated source follows its Form limit of 1–16,384 Unicode scalar values per
string, excluding NUL, and 65,536 aggregate UTF-8 bytes. Both Forms limit
`requiredSensitiveVars` to 64 names. The shared Runner ephemeral path retains
its 32,768-byte per-value limit as well as the Container Form limits. JSON
must be strict UTF-8 with unique keys. Diagnostics exclude values and input
names.

For an accepted Operation in `waiting_input`, the caller reloads the source
and passes the entire original map to the existing Host v2 client for that
same Operation. The helper does not retain or prove the original values; the
Host authorizes the continuation and checks equality. If the original map is
unavailable, the caller must stop and reconcile that Operation rather than
creating a new one or replaying a mutation.

To continue an accepted Container Operation, run an explicit Apply with the
same public request and original inputs. The Host may request a subset of
names. The Provider sends the original complete map on that Operation.

The environment source is process-local input, not durable storage or a
transport guarantee. Callers and runners remain responsible for controlling
which process receives it and for not placing its values in plans, state,
journals, logs, diagnostics, command arguments, or persistent files. The
intent journal may retain private-input names, but not values or value hashes.
This package makes no process-memory erasure claim. Its focused Go tests verify
local source selection and validation only; they do not qualify native
OpenTofu behavior, Runner input delivery or non-persistence, or live Host
interoperability/support.
