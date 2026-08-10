package captureone

import (
	"database/sql/driver"
	"fmt"
	"strconv"
)

// Capture One leaves a great many columns NULL, and stores some numbers as
// text. These scanners absorb both so callers get a usable zero value instead
// of a scan error.

type nullString struct {
	s     string
	valid bool
}

func (n *nullString) Scan(v any) error {
	if v == nil {
		*n = nullString{}
		return nil
	}
	switch t := v.(type) {
	case string:
		*n = nullString{t, true}
	case []byte:
		*n = nullString{string(t), true}
	default:
		*n = nullString{fmt.Sprint(t), true}
	}
	return nil
}

type nullInt struct {
	i     int64
	valid bool
}

func (n *nullInt) Scan(v any) error {
	if v == nil {
		*n = nullInt{}
		return nil
	}
	switch t := v.(type) {
	case int64:
		*n = nullInt{t, true}
	case float64:
		*n = nullInt{int64(t), true}
	case bool:
		*n = nullInt{b2i(t), true}
	case string:
		i, err := strconv.ParseInt(t, 10, 64)
		if err != nil {
			return nil // a non-numeric string in a numeric column: treat as unset
		}
		*n = nullInt{i, true}
	default:
		return fmt.Errorf("cannot scan %T into int", v)
	}
	return nil
}

type nullFloat struct {
	f     float64
	valid bool
}

func (n *nullFloat) Scan(v any) error {
	if v == nil {
		*n = nullFloat{}
		return nil
	}
	switch t := v.(type) {
	case float64:
		*n = nullFloat{t, true}
	case int64:
		*n = nullFloat{float64(t), true}
	case string:
		f, err := strconv.ParseFloat(t, 64)
		if err != nil {
			return nil
		}
		*n = nullFloat{f, true}
	default:
		return fmt.Errorf("cannot scan %T into float", v)
	}
	return nil
}

var (
	_ driver.Valuer = nullString{}
	_ driver.Valuer = nullInt{}
	_ driver.Valuer = nullFloat{}
)

func (n nullString) Value() (driver.Value, error) {
	if !n.valid {
		return nil, nil
	}
	return n.s, nil
}

func (n nullInt) Value() (driver.Value, error) {
	if !n.valid {
		return nil, nil
	}
	return n.i, nil
}

func (n nullFloat) Value() (driver.Value, error) {
	if !n.valid {
		return nil, nil
	}
	return n.f, nil
}

func b2i(b bool) int64 {
	if b {
		return 1
	}
	return 0
}
