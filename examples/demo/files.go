// Package demo contains only the fictional public sample documents.
package demo

import _ "embed"

//go:embed schedule.md
var Schedule string

//go:embed visitor-guide.md
var Guide string
