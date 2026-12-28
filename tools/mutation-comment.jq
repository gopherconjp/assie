def count(s): map(select(.status | IN(s))) | length;
def row($name):
  count("KILLED", "TIMED_OUT") as $caught | count("SURVIVED", "NOT_COVERED") as $missed
  | "| \($name) | \(if $caught + $missed == 0 then "-" else "\(1000 * $caught / ($caught + $missed) | round / 10)%" end) | \($caught) | \($missed) | \(count("ERROR")) |";

($changed | split("\n") | map({(.): true}) | add // {}) as $lines
| def on_changed_line: select($lines["\(.file):\(.line)"]);
  [$report[].results[]? | {status, line: .mutant.line, file: (.mutant.filePath | ltrimstr($root + "/"))}
    | on_changed_line | select(.status != "NOT_VIABLE")] as $mutants
| [$survivors[][] | on_changed_line
    | "- [\(.file):\(.line)](\($blob)\(.file)#L\(.line)) "
      + if .status == "NOT_COVERED" then "を通るテストがない" else "\(.change) \(.missing)" | gsub("\\s+"; " ") | .[0:300] end]
  | reduce .[] as $l ([]; if .[-1] == $l then . else . + [$l] end) as $todo
| ($missing | split("\n")) as $unfinished
| "## Mutation testing（gomu）\n",
  if $unfinished == [] then empty else
    "⚠️ 終わらなかったパッケージがあります。下の結果には入っていません: " + ($unfinished | map("`\(.)`") | join("、")) + "\n"
  end,
  if $mutants == [] and $unfinished != [] then empty
  elif $mutants == [] then "この PR で変わった行に、試せる変異はありませんでした。"
  else
    "この PR で変わった行をわざと書き換え、テストが落ちるかを確かめた結果です。\n",
    "| ファイル | スコア | 検出 | 見逃し | 実行エラー |\n| --- | ---: | ---: | ---: | ---: |",
    ($mutants | row("**合計**")),
    ($mutants | group_by(.file)[] | row("`\(.[0].file)`")),
    if $todo == [] then empty else
      "\nコードをわざと壊しても、テストが通ったところです。必要なものにだけテストを足してください。残っていてもマージできます。\n",
      "<details><summary>テストを足せそうなところ（\($todo | length) 件）</summary>\n",
      $todo[:100][],
      if ($todo | length) > 100 then "- ほか \(($todo | length) - 100) 件" else empty end,
      "\n</details>"
    end
  end
