# Start OpsAI and test with Postman

Use this guide after completing the [new-device setup](Local-Automation-Setup.md).
Run commands from the project root in Windows PowerShell.

## 1. Start the project

Open Docker Desktop and wait for its engine, then run:

```powershell
powershell -NoProfile -ExecutionPolicy Bypass -File scripts/start-local.ps1
```

The script loads your private `.env`, starts/reuses PostgreSQL, applies pending
forward migrations, and starts the API. Wait for **API listening** and keep the
terminal open. With the example ports, PostgreSQL uses **5432** and the API uses
**8080**. You do not need to re-enter credentials each time.

## 2. Configure Postman

Open the local YAML collection **OpsAI API** from
[`api/postman/OpsAI API`](../api/postman/OpsAI%20API).

Set the collection variable `base_url` to `http://127.0.0.1:8080`.
If you changed HTTP_ADDRESS, use that port instead. Disable any active environment
that overrides `base_url` with a stale value. The incident request uses the
collection's dedicated `incident_device_id`.

## 3. Send requests in order

| Order | Request | Expected result |
| --- | --- | --- |
| 1 | System / Health | 200; `data.status = ok` |
| 2 | System / Readiness | 200; `data.status = ready` |
| 3 | Incidents - Manual / Create Incident Test Device | 201; saves `incident_device_id` |
| 4 | Incidents - Manual / Create Incident | 202; `status = open`, `analysis_status = queued` |
| 5 | Incidents - Manual / List Incidents | 200; summary items and cursor page |
| 6 | Incidents - Manual / List Incidents With Filters | 200; includes the created incident |
| 7 | Incidents - Manual / Get Created Incident | 200; full description/logs, job status, and `analysis` (null without a worker) |
| 8 | Incidents - Manual / Get Incident - Invalid UUID | 400; validation error |
| 9 | Incidents - Manual / Get Incident - Missing | 404; missing incident |

Inspect the test results after each request. The incident request checks status,
JSON content type, and the response envelope, UUID, and status values.

Run **Incidents - Manual** in order, or send its seven requests individually in that
order. It creates its own device, independent of the device CRUD folder and its
cleanup. After an incident references a device, deleting that device returns
**409 Conflict**. The cloud collection includes the incident read requests, detail assertions, and
the worker-result folder, following explicitly requested syncs. Refresh the collection to see them. Create Incident
saves `incident_id` for the detail request. Future edits still require explicit sync.

Incident requests create persistent records. Repeating POST creates another
incident and job. `queued` means the job is stored. Normal startup runs only the
API. The optional [fake worker](Worker-and-Analysis.md) runs against a separate
test database by default, or against the main database when explicitly
configured. The fake analyzer creates no AI findings; the
[Claude](Local-Automation-Setup.md#claude-worker) and
[OpenAI](Local-Automation-Setup.md#openai-worker) workers do, and are billed. Detail assertions accept any job status
with its matching incident status (for example `queued` with `open` or
`analyzing`, `completed` with `analyzed`), require `analysis` to be null unless
the job is completed, and check `source`, `model_name`, and `prompt_version`
(null for fake, set for Claude and OpenAI). To see a stored fake result, run **Incidents - Worker
Result** with the [main-database worker](Local-Automation-Setup.md#fake-worker-on-the-main-database)
or against the [isolated worker setup](Local-Automation-Setup.md#isolated-fake-worker);
it fails without a running worker. **Incidents - Review and Resolution** needs a
running worker too: it waits for the analysis, checks that a rejection without
notes is refused, records an accepted review, resolves the incident, checks that a
second resolve returns 409, and reads the resolved detail. Its records persist.
**Incidents - Similar Retrieval** also needs a running worker: it resolves an
incident with a unique alarm code, creates a second incident with the same code,
and checks that the second analysis lists the resolved one first in
`similar_incident_ids` and that evidence cites only retrieved incidents (with the
fake analyzer, it must cite the resolved one). Its records persist.
HTTP assertions do not replace the repository transaction integration tests.

## 4. Stop

Press **Ctrl+C** in the API terminal. PostgreSQL stays running.
To stop it while preserving data:

```powershell
docker compose --env-file .env.example stop postgres
```

The startup command starts it again next time. Never delete volumes or run Down
migrations as routine cleanup.

For automated System tests instead of an interactive API, run:

```powershell
powershell -NoProfile -ExecutionPolicy Bypass -File scripts/check-local.ps1
```

That command uses a temporary API on port 18080 and stops it afterward.
See the [setup guide](Local-Automation-Setup.md#troubleshooting) if startup fails.
