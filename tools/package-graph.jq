[inputs | select(. != "") | split(" -> ")
  | select(all(.[]; test("^(pkg|tools)\\.|test$") | not))
  | map(sub("^app\\.assistant\\..*"; "app.assistant"))
  | {from: .[0], to: .[1]} | select(.from != .to)]
| unique | group_by(.from) | map({(.[0].from): map(.to)}) | add
| {
    version: 3,
    workdir: ".",
    components: ([keys[], .[][]] | unique | map({(.): {in: "."}}) | add),
    deps: map_values({mayDependOn: .})
  }
