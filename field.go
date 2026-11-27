package z0

type Field struct {
	Name     string
	Type     Type
	Required bool
	// Filter lets a list be filtered by this field (?name=value, and for Int and
	// Time also ?name_gt, _gte, _lt, _lte) and gives it an index.
	Filter bool
	// Sort lets a list be sorted by this field (?sort=name or ?sort=-name) and
	// gives it an index. Only a Required Int or Time field can be sorted, so the
	// column is never NULL.
	Sort bool
	// Unique means no two live records have the same value here; a write that
	// would make one answers 409. A NULL is never equal to another. Not for Money.
	Unique bool
}
