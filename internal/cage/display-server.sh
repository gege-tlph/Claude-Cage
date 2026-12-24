#!/bin/bash
# A desktop's display, started with Xtigervnc's arguments: on a GPU output
# while the guest offers them (gpu-display, which becomes Xtigervnc itself
# when none is free), otherwise Xtigervnc. Either way this process is the
# display server, as the caller expects, and its command line starts with
# Xtigervnc: programs that look for the desktop among the processes know a
# display server by that name.
if [ -S /run/gpu-display/broker.sock ] && [ -x /usr/local/libexec/gpu-display ]; then
  exec -a Xtigervnc /usr/bin/python3 /usr/local/libexec/gpu-display x "$@"
fi
exec /usr/bin/Xtigervnc "$@"
