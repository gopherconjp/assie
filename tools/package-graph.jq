[inputs | select(. != "") | split(" -> ")
  | select(all(.[]; test("^(pkg|tools)\\.|test$") | not))
  | map(sub("^app\\.assistant\\..*"; "app.assistant"))
  | select(.[0] != .[1])]
| unique
| {
    version: 3,
    workdir: ".",
    components: (flatten | unique | map({(.): {in: "."}}) | add),
    deps: (group_by(.[0]) | map({(.[0][0]): {mayDependOn: map(.[1])}}) | add)
  }
