package check

// These helpers let the compiler work with checked types.

// Merge combines two types that should be the same, filling unknown parts
// of one from the other.
func Merge(a, b Type) Type {
	m, ok := merge(a, b)
	if !ok {
		return a
	}
	return m
}

// IsNever reports whether t is the type of code that never finishes.
func IsNever(t Type) bool { return isNever(t) }

// Complete reports whether t has no unknown parts.
func Complete(t Type) bool { return complete(t) }

// Unit is the type ().
var Unit Type = tUnit

// Bool is the type Bool.
var Bool Type = tBool

// IntType is the type Int.
var IntType Type = tInt

// StrType is the type Str.
var StrType Type = tStr

// WithArgs returns the same generic enum with the type arguments args.
func WithArgs(e *Enum, args []Type) *Enum {
	base := e
	if e.Origin != nil {
		base = e.Origin
	}
	return instEnum(base, args)
}
