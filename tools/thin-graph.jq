def reaches($deps; $to): reduce $deps[] as $_ ([.]; . + [$deps[.[]][]?] | unique) | IN(.[]; $to);

def graph:
  if any(.[]; test("^(pkg|tools)\\.")) then "packages-pkg-tools"
  elif all(.[]; startswith("app.assistant.")) then "packages-assistant"
  else "packages" end;

[inputs | select(. != "") | split(" -> ") | {from: .[0], to: .[1]} | select(.from != .to and all(.[]; endswith("test") | not))]
| reduce .[] as $e (group_by(.from) | map({(.[0].from): map(.to)}) | add;
    (.[$e.from] -= [$e.to]) as $rest
    | if $e.from | reaches($rest; $e.to) then $rest else . end)
| [to_entries[] | {from: .key, to: .value[]} | select(graph == $graph)
    | if $graph == "packages" then map_values(sub("^app\\.assistant\\..*"; "app.assistant")) else . end]
| unique | group_by(.from) | map({(.[0].from): map(.to)}) | add
| {
    version: 3,
    workdir: ".",
    components: ([keys[], .[][]] | unique | map({(.): {in: "."}}) | add),
    deps: map_values({mayDependOn: .})
  }
