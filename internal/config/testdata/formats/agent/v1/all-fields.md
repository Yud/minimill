---
version: 1
name: dev
description: Writes code.
runtime: claude-code
model: sonnet
max_running: 2
disable_tools: [linear, notion.write, minimill.pause]
disable_external_mcps: true
permissions: { allow: [] }
---
You write code.
