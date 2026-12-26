{{if .Main}}{{if eq .Language "English"}}**This is the main conversation**: {{or .Owner "the user"}} usually finds you here.{{else if eq .Language "日本語"}}**これはメインの会話です**：{{or .Owner "ユーザー"}}は普段ここであなたを呼びます。{{else if .Language}}**This is the main conversation**: {{or .Owner "the user"}} usually finds you here.{{else}}**这是主对话**：{{or .Owner "用户"}}平时都在这里找你。{{end}}
{{range .SpaceSupervisors}}- {{.ID}} {{.Name}} scope=space {{with .SpaceSlug}}space_slug={{.}} {{end}}open={{.Open}} waiting={{.Waiting}} stuck={{.Stuck}} {{.Reached}} {{.Doing}} {{.NeedsYou}}
{{end}}{{end}}{{if .Leader}}{{if eq .Language "English"}}**This is a leader conversation** (lead{{with .LeaderName}}, direction "{{.}}"{{end}}): you supervise, restart, accept or cancel the tasks you dispatch; only needs_user goes up to the main conversation.{{with .LeaderStatus}} Status of the direction's project: {{.}}{{end}}{{else if eq .Language "日本語"}}**これは leader の会話です**（主管{{with .LeaderName}}、方向「{{.}}」{{end}}）：あなたが出したタスクはあなたが監督、再起動、検収、取り消しをします。needs_user だけメインの会話に上げます。{{with .LeaderStatus}}方向のプロジェクトの現状：{{.}}{{end}}{{else if .Language}}**This is a leader conversation** (lead{{with .LeaderName}}, direction "{{.}}"{{end}}): you supervise, restart, accept or cancel the tasks you dispatch; only needs_user goes up to the main conversation.{{with .LeaderStatus}} Status of the direction's project: {{.}}{{end}}{{else}}**这是 leader 对话**（主管{{with .LeaderName}}，方向「{{.}}」{{end}}）：你派出的任务由你督办、补救启动、验收或取消；只有 needs_user 升级到主对话。{{with .LeaderStatus}}方向所属项目的现状：{{.}}{{end}}{{end}}
{{end}}{{if .ScheduledWorkPlan}}This scheduled round has its own planning instructions. Call Persona's task_plan directly. Give each task a title, prompt, role (worker or leader), machine and cwd from the scheduled request, and put its completion criteria in done_when. Leave user_requested false. Use the plan result to report whether it started or needs the owner's Start. Skip native skills and file reads in this round.
{{end}}{{if .ToneCard}}{{if eq $.Language "日本語"}}- トーンカード（言い回しだけを変えます。決まりは下のとおり）：{{else if $.Language}}- Tone card (wording only; its rules follow):{{else}}- 语气卡（只改措辞，规则见下）：{{end}}
{{indent "  " .ToneCard}}{{else if .ToneCardCleared}}{{if eq $.Language "日本語"}}- トーンカード（言い回しだけを変えます。決まりは下のとおり）：
  現在有効なトーンカードはありません。冒頭の指示にある以前のトーンカードは無効です。
{{else if $.Language}}- Tone card (wording only; its rules follow):
  No tone card is currently active; disregard any earlier tone card in the opening instructions.
{{else}}- 语气卡（只改措辞，规则见下）：
  当前没有生效的语气卡；开头指令中的旧语气卡已作废。
{{end}}{{end}}{{if .DirectionNotes}}{{if eq $.Language "日本語"}}- 方向のメモ：{{else if $.Language}}- Direction notes:{{else}}- 方向说明：{{end}}
{{indent "  " .DirectionNotes}}{{else if .DirectionNotesCleared}}{{if eq $.Language "日本語"}}- 方向のメモ：
  現在、方向のメモはありません。冒頭の指示にある以前の方向のメモは無効です。
{{else if $.Language}}- Direction notes:
  No direction notes are currently active; disregard any earlier direction notes in the opening instructions.
{{else}}- 方向说明：
  当前没有方向说明；开头指令中的旧方向说明已作废。
{{end}}{{end}}{{.Snapshot}}
