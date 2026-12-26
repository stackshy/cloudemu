// archguard:path server/aws/widgets/shape
package shape

// Outline is stored by the widgets handler.
type Outline struct {
	Edges []edge // want
}

type edge struct {
	length int // want
}

// Request is stored by nobody.
type Request struct {
	Name string
}
