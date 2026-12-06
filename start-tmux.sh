#!/bin/bash

# Ensure the 'githubridge' session exists
if ! tmux has-session -t githubridge 2>/dev/null; then
  # Create a new session named 'githubridge', detached
  cd /workspaces/githubridge
  tmux new-session -d -s githubridge
fi
