// archguard:path server/aws/thing
package thing

type wireError struct{ code string }

func (e *wireError) Error() string { return e.code }

type coder interface{ WireCode() string }
