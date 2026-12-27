package fcm

import (
	"strings"

	"github.com/stackshy/cloudemu/v2/errors"
)

const (
	conditionField = "message.condition"

	// maxConditionTopics is the number of topics a condition may name.
	maxConditionTopics = 5

	blanks = " \t\r\n"
)

// conditionParser reads a topic condition such as
// 'a' in topics && ('b' in topics || 'c' in topics). It keeps a count of open
// parentheses instead of recursing, so nesting in a request costs no stack.
type conditionParser struct {
	rest    string
	open    int  // parentheses not closed yet
	operand bool // a topic test, a "!" or a "(" comes next
	topics  map[string]struct{}
}

// checkCondition refuses a condition that is not a boolean expression of
// 'name' in topics tests, or that names more than five topics.
func checkCondition(cond string) error {
	p := conditionParser{rest: strings.TrimLeft(cond, blanks), operand: true, topics: map[string]struct{}{}}

	for p.rest != "" {
		step := p.operator
		if p.operand {
			step = p.topicTest
		}

		if err := step(); err != nil {
			return err
		}

		p.rest = strings.TrimLeft(p.rest, blanks)
	}

	if p.operand {
		return conditionError("it ends where 'name' in topics is expected")
	}

	if p.open > 0 {
		return conditionError("a parenthesis is not closed")
	}

	return nil
}

// topicTest reads one "(", one "!" or one 'name' in topics.
func (p *conditionParser) topicTest() error {
	switch p.rest[0] {
	case '(':
		p.open++
		p.rest = p.rest[1:]

		return nil
	case '!':
		p.rest = p.rest[1:]

		return nil
	}

	name, rest, ok := cutTopicTest(p.rest)
	if !ok {
		return errors.Newf(errors.InvalidArgument,
			"%s: invalid condition, expected 'name' in topics at %q", conditionField, p.rest)
	}

	if err := checkTopicName(conditionField, name); err != nil {
		return err
	}

	p.topics[name] = struct{}{}
	if len(p.topics) > maxConditionTopics {
		return errors.Newf(errors.InvalidArgument,
			"%s: a condition may name at most %d topics", conditionField, maxConditionTopics)
	}

	p.rest, p.operand = rest, false

	return nil
}

// operator reads what may follow a topic test: ")", "&&" or "||".
func (p *conditionParser) operator() error {
	if p.open > 0 && p.rest[0] == ')' {
		p.open--
		p.rest = p.rest[1:]

		return nil
	}

	for _, op := range []string{"&&", "||"} {
		if rest, ok := strings.CutPrefix(p.rest, op); ok {
			p.rest, p.operand = rest, true

			return nil
		}
	}

	return errors.Newf(errors.InvalidArgument,
		"%s: invalid condition, expected && or || at %q", conditionField, p.rest)
}

// cutTopicTest splits a leading 'name' in topics off s. The keywords match in
// any case.
func cutTopicTest(s string) (name, rest string, ok bool) {
	s, ok = strings.CutPrefix(s, "'")
	if !ok {
		return "", "", false
	}

	name, rest, ok = strings.Cut(s, "'")
	if !ok {
		return "", "", false
	}

	for _, word := range []string{"in", "topics"} {
		rest = strings.TrimLeft(rest, blanks)

		end := strings.IndexFunc(rest, notLetter)
		if end < 0 {
			end = len(rest)
		}

		if !strings.EqualFold(rest[:end], word) {
			return "", "", false
		}

		rest = rest[end:]
	}

	return name, rest, true
}

// notLetter reports whether r ends a keyword.
func notLetter(r rune) bool {
	return (r < 'a' || r > 'z') && (r < 'A' || r > 'Z')
}

// conditionError refuses an incomplete condition.
func conditionError(reason string) error {
	return errors.Newf(errors.InvalidArgument, "%s: invalid condition, %s", conditionField, reason)
}
