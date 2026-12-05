package rt

// This file is only copied into test builds.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
)

// Example is one compiled example block.
type Example struct {
	Name string
	Pos  int32
	Run  func()
}

// ExampleResult is the outcome of one example, printed as one line of
// JSON for the glass command to read.
type ExampleResult struct {
	Name   string   `json:"name"`
	Line   int32    `json:"line"`
	Col    int32    `json:"col"`
	Pass   bool     `json:"pass"`
	Errors []string `json:"errors,omitempty"`
	Output string   `json:"output,omitempty"`
}

var failures *[]string

// ExpectFailed records a failed expect without stopping the example.
func ExpectFailed(pos int32, src string, detail []string) {
	p := posAt(pos)
	msg := fmt.Sprintf("%s:%s: expect failed: %s", p.File, p, src)
	for _, d := range detail {
		msg += "\n    " + d
	}
	*failures = append(*failures, msg)
}

// RunExamples runs every example in a fresh sandbox and prints one JSON
// line per example.
func RunExamples(entry string, maxSteps int64, examples []Example) {
	enc := json.NewEncoder(os.Stdout)
	for _, ex := range examples {
		var buf bytes.Buffer
		Out, In, Sandbox, MaxSteps = &buf, nil, true, maxSteps
		reset(fmt.Sprintf("example %q", ex.Name), entry)
		var errs []string
		failures = &errs
		if err := Catch(ex.Run); err != nil {
			errs = append(errs, err.Error())
		}
		p := posAt(ex.Pos)
		enc.Encode(ExampleResult{Name: ex.Name, Line: p.Line, Col: p.Col, Pass: len(errs) == 0, Errors: errs, Output: buf.String()})
	}
}
