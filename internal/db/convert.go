package db

// ToIntPtr converts a nullable integer column.
// v: Value of the column; may be nil.
func ToIntPtr(v *int32) *int {
	if v == nil {
		return nil
	}
	n := int(*v)
	return &n
}

// ToInt32Ptr converts a value for a nullable integer column.
// v: Value within the range of the column; may be nil.
func ToInt32Ptr(v *int) *int32 {
	if v == nil {
		return nil
	}
	//nolint:gosec // values are validated within bounded minute, degree and elevation ranges
	n := int32(*v)
	return &n
}
