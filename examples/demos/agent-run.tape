# VHS tape for one governed Claude Code session against the Zero Trust Paper
# Company. Not run by hand: scripts/demo-record.sh fills the {{PLACEHOLDERS}},
# puts its ztd, claude, and transcript wrappers first on PATH, and runs `vhs`
# from the repository root, where the Gateway is already running. Everything on
# screen is the real CLI talking to the real Gateway.

Output "{{OUT}}/demo.mp4"
Output "{{OUT}}/demo.txt"

Require ztd
Require claude
Require transcript

Set Shell "bash"
Set FontFamily "DejaVu Sans Mono"
Set FontSize 17
Set Width 1600
Set Height 960
Set Framerate 30
Set Padding 28
Set Margin 24
Set MarginFill "#070b14"
Set WindowBar Colorful
Set BorderRadius 12
Set TypingSpeed 36ms
Set CursorBlink true
Set Theme "Catppuccin Mocha"

Hide
Type "export PS1='$ '; set +H"
Enter
Type "clear && cat {{OUT}}/card.txt"
Enter
Show
Sleep 4s

# Scene 1: the one-shot prompt, through the real launcher. The Gateway admits,
# executes, scrubs, and signs every tool call; the transcript shows each one.
Type `{{CMD}}`
Sleep 900ms
Enter
Wait+Line@{{TIMEOUT}}s /^\$$/
Sleep 6s

# Scene 2: the evidence the platform wrote while the agent worked.
Hide
Type "clear; rows=$((4 + $(cat {{OUT}}/calls)))"
Enter
Show
Sleep 600ms
Type `ztd audit event-receipts --app {{APP_ID}} | head -n "$rows"`
Sleep 850ms
Enter
Wait+Line@30s /^\$$/
Sleep 4s
Type "ztd audit verify --from-seq {{FROM_SEQ}}"
Sleep 850ms
Enter
Wait+Line@60s /^\$$/
Sleep 4s

# Scene 3: the same Gateway, live, in the SSE-fed console.
Type "ztd tui"
Sleep 800ms
Enter
Sleep 4500ms
Type "5"
Sleep 4500ms
Type "q"
Sleep 1s
