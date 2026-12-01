Output "demo.gif"

Set Shell "bash"
Set FontSize 16
Set Width 1200
Set Height 720
Set Theme "Dracula"
Set Padding 20
Set Framerate 20
Set WaitTimeout 3m

# Replays a captured run instead of running one: no model requests, and the
# wait is cut short. Recording a run live at full length filled tmpfs /tmp
# with frames and froze the machine. To record it again, DEMO being an
# absolute path outside the repo (the capture is not committed):
#   make build
#   python3 scripts/demo/demo.py record $DEMO     (spends one run's requests,
#                                            and a planner call for the refine)
#   python3 scripts/demo/demo.py cut $DEMO
#   DEMO=$DEMO vhs demo.tape
#   scripts/demo/shrink.sh demo.gif
# The recording opens on the start screen, not on a prompt, and ends on
# the run's sources in the knowledge base; grep drops the capture ids, several
# lines each, and the excerpts. Show it for approval before committing it.
Hide
Type `export PS1='$ ' XDG_CACHE_HOME="$DEMO/cache"; drsh() { "$DRSH" "$@"; }; DRSH="$PWD/drsh"; run() { clear; scriptreplay -t "$DEMO/demo.timing" "$DEMO/demo.tty" >/dev/tty; clear; }; cd "$DEMO/work"; clear`
Enter
Wait /\$ ?$/
Type "run"
Enter
Sleep 500ms
Show
Wait+Line /^\$ ?$/
Sleep 300ms
Type@25ms `drsh kb search "expert routing" --limit 3 | grep -Ev "id:|excerpt:"`
Sleep 400ms
Enter
Sleep 4s
