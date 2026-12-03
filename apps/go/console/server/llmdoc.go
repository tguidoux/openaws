package main

import _ "embed"

// llmDoc is the LLM-oriented documentation of the console served at /llm.txt
// and /llms.txt. Update llm.txt when the console API changes.
//
//go:embed llm.txt
var llmDoc []byte
