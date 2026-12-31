package rules

type v2 struct{ minExtraDays int }

// A
func (r v2) inlineCommand(extra int) bool {
	return extra >= r.minExtraDays && extra <= 366
}

func (r v2) inlineStart(initial, extra int) decision {
	if initial < 0 || initial >= 366 {
		return unavailable
	}
	if extra < r.minExtraDays || extra > 366-initial {
		return invalid
	}
	return allowed
}

// B
func (r v2) sharedCommand(extra int) bool {
	return r.inRange(extra, 366)
}

func (r v2) sharedStart(initial, extra int) decision {
	if initial < 0 || initial >= 366 {
		return unavailable
	}
	if !r.inRange(extra, 366-initial) {
		return invalid
	}
	return allowed
}

func (r v2) inRange(extra, maximum int) bool {
	return extra >= r.minExtraDays && extra <= maximum
}
