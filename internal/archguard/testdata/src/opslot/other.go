// archguard:path providers/gcp/gcs/gcs.go
package gcs

type buffer struct{}

func (buffer) Fill(string) {}

func use(b buffer) { b.Fill("x") }
