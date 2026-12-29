package rules

type v1 struct{}

// A
func (r v1) inlineCommand(extra int) bool {
	return extra >= 1 && extra <= 366
}

func (r v1) inlineStart(initial, extra int) decision {
	if initial < 0 || initial >= 366 {
		return unavailable
	}
	if extra < 1 || extra > 366-initial {
		return invalid
	}
	return allowed
}

// B
func (r v1) sharedCommand(extra int) bool {
	return r.inRange(extra, 366)
}

func (r v1) sharedStart(initial, extra int) decision {
	if initial < 0 || initial >= 366 {
		return unavailable
	}
	if !r.inRange(extra, 366-initial) {
		return invalid
	}
	return allowed
}

func (r v1) inRange(extra, maximum int) bool {
	return extra >= 1 && extra <= maximum
}
