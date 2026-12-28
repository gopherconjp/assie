def reaches($deps; $to): reduce $deps[] as $_ ([.]; . + [$deps[.[]][]?] | unique) | IN(.[]; $to);

[inputs | select(. != "") | split(" -> ") | {from: .[0], to: .[1]} | select(.from != .to)]
| reduce .[] as $e (group_by(.from) | map({(.[0].from): map(.to)}) | add;
    (.[$e.from] -= [$e.to]) as $rest
    | if $e.from | reaches($rest; $e.to) then $rest else . end)
| [to_entries[] | {from: .key, to: .value[]} | select(any(.[]; test("^(pkg|tools)\\.")) == ($graph == "packages-pkg-tools"))]
| group_by(.from) | map({(.[0].from): map(.to)}) | add
| {
    version: 3,
    workdir: ".",
    components: ([keys[], .[][]] | unique | map({(.): {in: "."}}) | add),
    deps: map_values({mayDependOn: .})
  }
