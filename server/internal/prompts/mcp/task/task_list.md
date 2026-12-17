{{if .Sota}}{{if eq .Lang "ja"}}タスクを更新順に一覧表示。既定は未完了。タイトルとメモを検索し、next_cursor で次へ。{{else if eq .Lang "en"}}List tasks by update time. Defaults to open tasks. Search titles and notes, or use next_cursor to continue.{{else}}按更新时间列出任务，默认显示未完成项。可搜索标题和备注，或用 next_cursor 翻页。{{end}}{{else}}{{if eq .Lang "ja"}}更新順に一覧表示（既定は未完了）。query でタイトルとメモを検索し、next_cursor で次へ。件数は全表示タスクの集計。{{else if eq .Lang "en"}}List by latest update (open by default). query searches titles and notes; pass next_cursor as cursor for the next page. Counts cover all visible tasks.{{else}}按更新排序，默认未完成；query 搜标题/备注，cursor 翻页。计数含全部可见任务。{{end}}{{end}}

```json
{
  "type": "object",
  "additionalProperties": false,
  "properties": {
    "filter": {"type": "string", "enum": ["active", "needs_you", "closed", "all"], "default": "active"},
    "query": {"type": "string"},
    "limit": {"type": "integer", "minimum": 1, "maximum": 200, "default": 50},
    "cursor": {"type": "string"}
  }
}
```
