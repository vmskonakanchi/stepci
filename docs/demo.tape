Output docs/demo.gif

Require bash

Set Shell "bash"
Set FontSize 16
Set Width 1150
Set Height 700
Set Padding 18
Set Theme "Catppuccin Mocha"
Set TypingSpeed 50ms

Hide
Type "cp /vhs/stepci /usr/local/bin/stepci && mkdir -p /tmp/demo-repo/examples && cp /vhs/examples/demo.yml /tmp/demo-repo/examples/demo.yml && cd /tmp/demo-repo && export PS1='$ ' && unset EDITOR VISUAL"
Enter
Sleep 500ms
Type "clear"
Enter
Sleep 500ms
Show

Type "stepci run examples/demo.yml"
Enter
Wait+Line@20s /stepci \[step 3:/
Sleep 2200ms

Type "shell"
Enter
Wait+Line@10s /\/github\/workspace #/
Sleep 1100ms
Type "ls"
Enter
Sleep 1700ms
Type "exit"
Enter
Wait+Line@10s /stepci \[step 3:/
Sleep 1100ms

Type "edit"
Enter
Wait+Line@5s /edit>/
Sleep 900ms
Type "ls ./migrations"
Enter
Wait+Line@5s /edit>/
Sleep 500ms
Type 'echo "Migrations applied!"'
Enter
Wait+Line@5s /edit>/
Sleep 500ms
Type "."
Enter
Wait+Line@5s /stepci \[step 3:/
Sleep 1100ms

Type "retry"
Enter
Wait+Line@15s /stepci \[step 3:/
Sleep 1800ms

Type "diff"
Enter
Wait+Line@5s /stepci \[step 3:/
Sleep 2000ms

Type "export"
Enter
Wait+Line@5s /stepci \[step 3:/
Sleep 1400ms

Type "continue"
Enter
Wait+Screen@15s /completed successfully/
Sleep 3300ms
