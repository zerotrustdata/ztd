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
Set FontSize 18
Set Width 1600
Set Height 960
Set Padding 24
Set Margin 24
Set MarginFill "#11111b"
Set WindowBar Colorful
Set BorderRadius 10
Set TypingSpeed 20ms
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
#
# Every wait is for the bare `$` prompt on the cursor line. VHS's Wait+Screen
# reads the first screenful of the scrollback, not the visible screen, so it
# never sees output that has scrolled. demo-record.sh checks what each command
# printed after the take.
Type `{{CMD}}`
Sleep 800ms
Enter
Wait+Line@{{TIMEOUT}}s /^\$$/
Sleep 8s

# Scene 2: the evidence the platform wrote while the agent worked. The newest
# receipts come first; rows is the table's 4 header lines plus one per governed
# call the transcript counted in this take.
Hide
Type "clear; rows=$((4 + $(cat {{OUT}}/calls)))"
Enter
Show
Type `ztd audit event-receipts --app {{APP_ID}} | head -n "$rows"`
Enter
Wait+Line@30s /^\$$/
Sleep 4s
Type "ztd audit verify --from-seq {{FROM_SEQ}}"
Enter
Wait+Line@60s /^\$$/
Sleep 4s

# Scene 3: the same Gateway, live, in the SSE-fed console.
Type "ztd tui"
Enter
Sleep 5s
Type "5"
Sleep 5s
Type "q"
Sleep 1s
