package achievement

// All returns every badge definition in appendix G order (#1..#48).
//
// The order is part of the contract-ish surface (front end renders definitions in
// this order) and is asserted by tests.
func All() []Definition {
	defs := make([]Definition, 0, 48)
	defs = append(defs, totalRules()...)
	defs = append(defs, submissionRules()...)
	defs = append(defs, timingRules()...)
	defs = append(defs, streakRules()...)
	defs = append(defs, dailyRules()...)
	defs = append(defs, siteRules()...)
	defs = append(defs, teamRules()...)
	defs = append(defs, accountRules()...)
	return defs
}

// DefinitionByKey looks up one badge definition.
func DefinitionByKey(key string) (Definition, bool) {
	for _, def := range All() {
		if def.Key == key {
			return def, true
		}
	}
	return Definition{}, false
}

// Keys returns every badge key in definition order.
func Keys() []string {
	defs := All()
	out := make([]string, 0, len(defs))
	for _, def := range defs {
		out = append(out, def.Key)
	}
	return out
}
