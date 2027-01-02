package firestore

import dbdriver "github.com/stackshy/cloudemu/v2/services/database/driver"

// serverValueRequestTime is the SERVER_VALUE enum the SDK sends for a
// ServerTimestamp sentinel.
const serverValueRequestTime serverValue = "REQUEST_TIME"

// driverTransforms decodes the field transforms of a write. A transform sets one
// kind; the driver refuses one with none or several.
func driverTransforms(in []fieldTransform) []dbdriver.FirestoreTransform {
	out := make([]dbdriver.FirestoreTransform, len(in))

	for i := range in {
		out[i] = driverTransform(&in[i])
	}

	return out
}

func driverTransform(ft *fieldTransform) dbdriver.FirestoreTransform {
	t := dbdriver.FirestoreTransform{Path: splitFieldPath(ft.FieldPath)}
	add := func(op dbdriver.FirestoreTransformOp) {
		if t.Op == 0 {
			t.Op = op
			return
		}

		t.Also = append(t.Also, op)
	}

	if ft.SetToServerValue != nil { // set but empty is still a kind, one to refuse
		add(dbdriver.FirestoreServerTime)

		if *ft.SetToServerValue != serverValueRequestTime {
			t.Operand = string(*ft.SetToServerValue)
		}
	}

	for _, n := range []struct {
		op      dbdriver.FirestoreTransformOp
		operand *value
	}{
		{dbdriver.FirestoreIncrement, ft.Increment},
		{dbdriver.FirestoreMaximum, ft.Maximum},
		{dbdriver.FirestoreMinimum, ft.Minimum},
	} {
		if n.operand != nil {
			add(n.op)

			t.Operand = firestoreValueToGo(*n.operand)
		}
	}

	for _, a := range []struct {
		op       dbdriver.FirestoreTransformOp
		elements *arrayValue
	}{{dbdriver.FirestoreAppendMissing, ft.AppendMissingElements}, {dbdriver.FirestoreRemoveAll, ft.RemoveAllFromArray}} {
		if a.elements != nil {
			add(a.op)

			t.Elements = goElements(a.elements)
		}
	}

	return t
}

func goElements(arr *arrayValue) []any {
	out := make([]any, len(arr.Values))
	for i := range arr.Values {
		out[i] = firestoreValueToGo(arr.Values[i])
	}

	return out
}
