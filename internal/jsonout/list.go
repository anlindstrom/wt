package jsonout

import "encoding/json"

// List is a list that --json never prints as null: a nil List is []. A field
// whose schema allows null is a plain slice instead.
type List[T any] []T

// MarshalJSON writes l as an array.
func (l List[T]) MarshalJSON() ([]byte, error) {
	if l == nil {
		return []byte("[]"), nil
	}
	return json.Marshal([]T(l))
}
