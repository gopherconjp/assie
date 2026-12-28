def reaches($deps; $to): reduce $deps[] as $_ ([.]; . + [$deps[.[]][]?] | unique) | IN(.[]; $to);

[inputs | select(. != "") | split(" -> ") | {from: .[0], to: .[1]} | select(.from != .to)]
| reduce .[] as $e (group_by(.from) | map({(.[0].from): map(.to)}) | add;
    (.[$e.from] -= [$e.to]) as $rest
    | if $e.from | reaches($rest; $e.to) then $rest else . end)
| {
    version: 3,
    workdir: ".",
    components: ([keys[], .[][]] | unique | map({(.): {in: "."}}) | add),
    deps: map_values({mayDependOn: .})
  }
