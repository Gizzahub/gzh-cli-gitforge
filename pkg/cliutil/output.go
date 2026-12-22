// Copyright (c) 2025 Gizzahub
// SPDX-License-Identifier: MIT

package cliutil

import (
	"bytes"
	"encoding/json"
	"io"

	"github.com/gizzahub/gzh-cli-core/cli"
)

// WriteJSON writes the given value as JSON to the writer.
// If verbose is true, it pretty-prints with indentation.
func WriteJSON(w io.Writer, v any, verbose bool) error {
	encoder := json.NewEncoder(w)
	if verbose {
		encoder.SetIndent("", "  ")
	}
	// Avoid escaping HTML characters if not strictly necessary,
	// but default is typically fine. Let's keep it standard.
	return encoder.Encode(v)
}

// llmEmptyResult is written when the formatter has nothing to print.
const llmEmptyResult = "RESULT: none\n"

// WriteLLM writes the given value as LLM-formatted structure.
// This uses gzh-cli-core/cli's Output formatter set to "llm".
//
// The formatter drops zero values to save tokens, so a result whose fields are
// all zero formats to nothing. A caller cannot tell that from lost output;
// WriteLLM writes an explicit marker instead.
func WriteLLM(w io.Writer, v any) error {
	var buf bytes.Buffer
	if err := cli.NewOutput().SetWriter(&buf).SetFormat("llm").Print(v); err != nil {
		return err
	}
	if buf.Len() == 0 {
		buf.WriteString(llmEmptyResult)
	}
	_, err := buf.WriteTo(w)
	return err
}
