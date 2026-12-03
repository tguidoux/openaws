package main

import _ "embed"

// llmDoc is the LLM-oriented API documentation served at /llm.txt and
// /llms.txt by the API and the web UI. Update llm.txt when the API changes.
//
//go:embed llm.txt
var llmDoc []byte
