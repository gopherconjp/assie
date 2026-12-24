import { useMemo } from "react";
import { ago, time } from "./format";
import { arrange } from "./graph/arrange";
import { Graph } from "./graph/Graph";
import type { Entry, Failure, Health, Snapshot, State } from "./report";

const QUIET_AFTER = 3 * 60 * 1000;

const STATES: Record<State, { tone: string; label: string; note: string }> = {
  up: { tone: "good", label: "動作中", note: "応答しています" },
  silent: { tone: "warn", label: "応答なし", note: "停止かどうかを確認中です" },
  down: { tone: "bad", label: "停止中", note: "再起動の結果は DM に届きます" },
};

function Row({ name, value }: { name: string; value: string | number }) {
  return (
    <div>
      <dt>{name}</dt>
      <dd>{value}</dd>
    </div>
  );
}

function Life({ entry, now, reported }: { entry: Entry; now: number; reported: boolean }) {
  const { report, receivedAt } = entry;
  const last = STATES[report.state];
  const { tone, label, note } = reported
    ? last
    : {
        tone: "quiet",
        label: "状態不明",
        note: `報告がありません（最後は${last.label}）`,
      };
  return (
    <section>
      <div className={`state ${tone}`}>{label}</div>
      <p>{note}</p>
      <dl>
        <Row name="最後の報告" value={`${time(receivedAt)}（${ago(now - receivedAt)}）`} />
        <Row name="最後の応答" value={time(report.lastAlive)} />
      </dl>
    </section>
  );
}

function Counts({ health }: { health: Health }) {
  return (
    <section>
      <h2>件数</h2>
      <dl className="counts">
        <Row name="作業中" value={health.running} />
        <Row name="待っている依頼" value={health.waiting} />
        <Row name="答え待ち" value={health.unanswered} />
      </dl>
    </section>
  );
}

function Errors({ errors }: { errors: Failure[] }) {
  return (
    <section>
      <h2>最近のエラー</h2>
      <div className="errors" tabIndex={0} role="region" aria-label="最近のエラー">
        <ul>
          {errors.length === 0 && <li>ありません</li>}
          {errors.toReversed().map((e, i) => (
            <li key={i}>
              <time>{time(e.at)}</time>
              {` ${e.kind}`}
            </li>
          ))}
        </ul>
      </div>
    </section>
  );
}

function Processes({
  health,
  state,
  reported,
}: {
  health: Health;
  state: State;
  reported: boolean;
}) {
  const parts = useMemo(() => arrange(health, state, reported), [health, state, reported]);
  return (
    <section>
      <h2>プロセス</h2>
      <Graph parts={parts} />
    </section>
  );
}

function Status({ entry, now }: { entry: Entry; now: number }) {
  const { health, state, errors } = entry.report;
  const reported = now - entry.receivedAt <= QUIET_AFTER;
  return (
    <>
      <Life entry={entry} now={now} reported={reported} />
      {health ? (
        <Counts health={health} />
      ) : (
        <section>
          <p>バージョンと件数は、まだ届いていません。</p>
        </section>
      )}
      <Errors errors={errors} />
      {health && <Processes health={health} state={state} reported={reported} />}
    </>
  );
}

export function App({ snapshot, stale }: { snapshot: Snapshot; stale: boolean }) {
  return (
    <>
      <header>
        <h1>assie の様子</h1>
        <span className="bad" hidden={!stale}>
          画面を更新できていません
        </span>
      </header>
      <main>
        {snapshot.entry ? (
          <Status entry={snapshot.entry} now={snapshot.now} />
        ) : (
          <section>
            <p>見張りからの報告は、まだ届いていません。</p>
          </section>
        )}
      </main>
    </>
  );
}
