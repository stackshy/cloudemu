package dynamodb

import (
	dbdriver "github.com/stackshy/cloudemu/v2/services/database/driver"
)

// attributeUpdate is one entry of UpdateItem's legacy AttributeUpdates map.
type attributeUpdate struct {
	Action string `json:"Action"`
	Value  any    `json:"Value"`
}

// expectedAttribute is one entry of the legacy Expected map.
type expectedAttribute struct {
	Value              any    `json:"Value"`
	Exists             *bool  `json:"Exists"`
	ComparisonOperator string `json:"ComparisonOperator"`
	AttributeValueList []any  `json:"AttributeValueList"`
}

// legacyExpected is the legacy conditional part of a write request.
type legacyExpected struct {
	Expected            map[string]expectedAttribute `json:"Expected"`
	ConditionalOperator string                       `json:"ConditionalOperator"`
}

func legacyValue(raw any) dbdriver.LegacyValue {
	if raw == nil {
		return dbdriver.LegacyValue{}
	}

	return dbdriver.LegacyValue{Value: dbdriver.UnmarshalAttributeValue(raw), Set: true}
}

// toDriver decodes the Expected map, nil when the request has none.
func (l *legacyExpected) toDriver() map[string]dbdriver.ExpectedAttribute {
	if l.Expected == nil {
		return nil
	}

	out := make(map[string]dbdriver.ExpectedAttribute, len(l.Expected))

	for name, e := range l.Expected {
		attr := dbdriver.ExpectedAttribute{
			Value: legacyValue(e.Value), Exists: e.Exists, ComparisonOperator: e.ComparisonOperator,
		}

		if e.AttributeValueList != nil {
			attr.Values = make([]any, len(e.AttributeValueList))
			for i, raw := range e.AttributeValueList {
				attr.Values[i] = dbdriver.UnmarshalAttributeValue(raw)
			}
		}

		out[name] = attr
	}

	return out
}

// legacyUpdates decodes the AttributeUpdates map, nil when the request has none.
func legacyUpdates(updates map[string]attributeUpdate) map[string]dbdriver.AttributeUpdate {
	if updates == nil {
		return nil
	}

	out := make(map[string]dbdriver.AttributeUpdate, len(updates))
	for name, u := range updates {
		out[name] = dbdriver.AttributeUpdate{Action: u.Action, Value: legacyValue(u.Value)}
	}

	return out
}
