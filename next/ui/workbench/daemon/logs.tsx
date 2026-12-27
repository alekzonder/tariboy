import { useState, useEffect } from "react";
import { Button, SearchInput, Select } from "@tariboy/design-system";
import { RefreshCw, Search } from "lucide-react";

import type { DaemonLogsResult, createCoreClient } from "@tariboy/core-client";
export function Logs({
  offline,
  api,
}: {
  offline: boolean;
  api: ReturnType<typeof createCoreClient>["daemon"];
}) {
  const [rowsData, set] = useState<DaemonLogsResult>(null);
  const [refresh, update] = useState(0);
  const [error, fail] = useState(false);
  const [busy, load] = useState(false);
  useEffect(() => {
    if (offline) return;
    const controller = new AbortController();
    load(true);
    void api
      .logs({}, { signal: controller.signal })
      .then(
        (rows) => {
          if (controller.signal.aborted) return;
          set(rows);
          fail(false);
        },
        () => {
          if (!controller.signal.aborted) fail(true);
        },
      )
      .finally(() => {
        if (!controller.signal.aborted) load(false);
      });
    return () => controller.abort();
  }, [api, offline, refresh]);
  const records = (rowsData ?? [])
    .map((r) => [
      r.time,
      r.level,
      r.component,
      [r.message, r.request_id, r.operation_id && "#" + r.operation_id]
        .filter(Boolean)
        .join(" · "),
    ])
    .reverse();
  const [query, search] = useState("");
  const [level, filter] = useState("All levels");

  const levels = ["All levels", "Debug", "Info", "Warn", "Error"];
  const rows = records.filter(
    (row) =>
      levels.findIndex((item) => item.toLowerCase() === row[1]) >=
        levels.indexOf(level) &&
      row.join(" ").toLowerCase().includes(query.trim().toLowerCase()),
  );
  return (
    <>
      <div className="daemon-actions log-tools">
        <div>
          <Search aria-hidden />
          <SearchInput
            aria-label="Search daemon logs"
            placeholder="Search logs"
            value={query}
            onChange={(e) => search(e.target.value)}
          />
        </div>
        <Select
          aria-label="Minimum severity"
          value={level}
          options={levels}
          onChange={(e) => filter(e.target.value)}
        />
        <Button
          variant="outlined"
          disabled={offline || busy}
          onClick={() => update(refresh + 1)}
        >
          <RefreshCw aria-hidden />
          Refresh
        </Button>
      </div>
      <div className="log-meta" role="status">
        {rows.length} matching {rows.length === 1 ? "entry" : "entries"} ·{" "}
        {busy ? "Loading…" : "Latest " + records.length + " · UTC"}
      </div>
      {error && (
        <p role="alert">
          Could not refresh logs. Check the connection and permissions.
        </p>
      )}
      {rows.length ? (
        <ol aria-label="Daemon log entries">
          {rows.map(([time, severity, source, text], index) => (
            <li key={index}>
              <time title={time}>{time.slice(11, 19)}</time>
              <b data-level={severity}>{severity}</b>
              <span>{source}</span>
              <span>{text}</span>
            </li>
          ))}
        </ol>
      ) : busy || error ? null : (
        <div className="daemon-actions">
          No matching entries.
          <Button
            variant="outlined"
            onClick={() => {
              search("");
              filter("All levels");
            }}
          >
            Clear filters
          </Button>
        </div>
      )}
    </>
  );
}
