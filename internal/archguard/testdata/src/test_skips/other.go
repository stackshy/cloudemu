package p

type lexer struct{}

func (lexer) Skip(int) {}

func next(l lexer) { l.Skip(1) }
