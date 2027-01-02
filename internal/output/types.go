// Package output renders command results as table (human), json, csv, or
// ndjson (spec §6.8). Table is the default for TTYs; scripts select a machine
// format via -o/--output or the `output` setting.
//
// THIS FILE IS THE FROZEN CONTRACT consumed by internal/cli.
package output

// Mode is an output format.
type Mode string

// Mode values name the supported output formats.
const (
	ModeTable  Mode = "table"
	ModeJSON   Mode = "json"
	ModeCSV    Mode = "csv"
	ModeNDJSON Mode = "ndjson"
)

// ValidModes lists accepted -o values.
var ValidModes = []Mode{ModeTable, ModeJSON, ModeCSV, ModeNDJSON}

// Parse validates and normalizes a mode string ("" -> ModeTable).
// Implemented in render.go.

// Table is renderable tabular data. Rows are pre-stringified by commands, for
// table and csv output. JSONItems are the objects that json and ndjson output
// prints.
type Table struct {
	Columns []string
	Rows    [][]string
	// JSONItems holds one element per row. An element that is a struct prints
	// only the fields that struct has.
	JSONItems []any
	// Single says that the table is the view of one object, which json output
	// prints by itself. Without it, json output is an array, whatever its length.
	Single bool
}
