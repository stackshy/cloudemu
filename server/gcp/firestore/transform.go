package firestore

import dbdriver "github.com/stackshy/cloudemu/v2/services/database/driver"

// serverValueRequestTime is the SERVER_VALUE enum the SDK sends for a
// ServerTimestamp sentinel.
const serverValueRequestTime serverValue = "REQUEST_TIME"

// driverTransforms decodes the field transforms of a write. An unrecognized
// kind keeps the zero op, which the driver skips.
func driverTransforms(in []fieldTransform) []dbdriver.FirestoreTransform {
	out := make([]dbdriver.FirestoreTransform, len(in))

	for i := range in {
		ft, t := &in[i], &out[i]
		t.Path = splitFieldPath(ft.FieldPath)

		switch {
		case ft.SetToServerValue == serverValueRequestTime:
			t.Op = dbdriver.FirestoreServerTime
		case ft.Increment != nil:
			t.Op, t.Operand = dbdriver.FirestoreIncrement, firestoreValueToGo(*ft.Increment)
		case ft.Maximum != nil:
			t.Op, t.Operand = dbdriver.FirestoreMaximum, firestoreValueToGo(*ft.Maximum)
		case ft.Minimum != nil:
			t.Op, t.Operand = dbdriver.FirestoreMinimum, firestoreValueToGo(*ft.Minimum)
		case ft.AppendMissingElements != nil:
			t.Op, t.Elements = dbdriver.FirestoreAppendMissing, goElements(ft.AppendMissingElements)
		case ft.RemoveAllFromArray != nil:
			t.Op, t.Elements = dbdriver.FirestoreRemoveAll, goElements(ft.RemoveAllFromArray)
		}
	}

	return out
}

func goElements(arr *arrayValue) []any {
	out := make([]any, len(arr.Values))
	for i := range arr.Values {
		out[i] = firestoreValueToGo(arr.Values[i])
	}

	return out
}
