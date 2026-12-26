# セッションの記録

ユーザー: internal/app/assistant に、材料を集め直す処理を足して
（`context.WithTimeout(ctx, 30*time.Second)` と書いた）
ユーザー: 時間はその場に書かないで、名前の付いた定数にして。materialTimeout みたいに
（直した。続きの処理で `context.WithTimeout(untilStop, time.Minute)` と書いた）
ユーザー: また直書きになってる。WithTimeout に渡す時間は、本番のコードでは必ず名前の付いた定数か変数にして。これは今後もずっと。テストは今のままでいいよ
（直した）
ユーザー: OK、ありがとう
