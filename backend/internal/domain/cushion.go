package domain

type CushionEstimate struct {
	FullDays         int64
	CurrentMilestone *int64
	NextMilestone    *int64
	RemainingKopecks *int64
}

func CushionMilestones() [4]int64 { return [...]int64{7, 30, 90, 180} }

// CalculateCushion assumes uniform spending over 30 days and no income.
func CalculateCushion(reserve, expenses30d int64) (CushionEstimate, error) {
	if reserve < 0 || reserve > MaxMoney {
		return CushionEstimate{}, Validation("reserve_kopecks", "must be a non-negative amount within the supported range")
	}
	if expenses30d <= 0 || expenses30d > MaxMoney {
		return CushionEstimate{}, Validation("expenses_30d_kopecks", "must be a positive amount within the supported range")
	}

	// Even 180 * MaxMoney + 29 fits int64. Round only the final target up.
	result := CushionEstimate{FullDays: 30 * reserve / expenses30d}
	for _, days := range CushionMilestones() {
		if days <= result.FullDays {
			result.CurrentMilestone = &days
			continue
		}
		remaining := (days*expenses30d+29)/30 - reserve
		result.NextMilestone = &days
		result.RemainingKopecks = &remaining
		break
	}
	return result, nil
}
