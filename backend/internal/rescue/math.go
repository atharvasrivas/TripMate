package rescue

import "strings"

// CategoryCostMinor holds TripMate's deterministic INR category-cost table in integer minor units (paise).
var CategoryCostMinor = map[string]int64{
	"sightseeing": 50000,  // ₹500
	"food":        80000,  // ₹800
	"hotel":       350000, // ₹3,500
	"activity":    120000, // ₹1,200
	"transit":     40000,  // ₹400
}

// EstimateVenueCostMinor returns deterministic cost in integer minor units (paise) and its costSource.
func EstimateVenueCostMinor(category string, freeOSM bool) (int64, string) {
	if freeOSM {
		return 0, "free_osm"
	}
	if cost, ok := CategoryCostMinor[strings.ToLower(strings.TrimSpace(category))]; ok {
		return cost, "estimated_category_cost"
	}
	return CategoryCostMinor["sightseeing"], "estimated_category_cost"
}

// InferCategoryFromGeoapify maps canonical TripMate categories or Geoapify category tags to TripMate's 5 locked stop categories.
func InferCategoryFromGeoapify(categories []string, name string) string {
	for _, cat := range categories {
		lower := strings.ToLower(strings.TrimSpace(cat))
		switch lower {
		case "sightseeing", "food", "hotel", "activity", "transit":
			return lower
		}
		switch {
		case strings.HasPrefix(lower, "catering."):
			return "food"
		case strings.HasPrefix(lower, "accommodation."):
			return "hotel"
		case strings.HasPrefix(lower, "service.beauty.spa"), strings.HasPrefix(lower, "commercial.art"), strings.HasPrefix(lower, "entertainment.cinema"):
			return "activity"
		case strings.HasPrefix(lower, "entertainment.museum"), strings.HasPrefix(lower, "entertainment.culture"), strings.HasPrefix(lower, "commercial.shopping_mall"):
			return "sightseeing"
		}
	}
	lowerName := strings.ToLower(name)
	switch {
	case strings.Contains(lowerName, "cafe"), strings.Contains(lowerName, "coffee"), strings.Contains(lowerName, "roastery"), strings.Contains(lowerName, "restaurant"), strings.Contains(lowerName, "bistro"):
		return "food"
	case strings.Contains(lowerName, "spa"), strings.Contains(lowerName, "studio"), strings.Contains(lowerName, "workshop"), strings.Contains(lowerName, "yoga"), strings.Contains(lowerName, "cinema"):
		return "activity"
	default:
		return "sightseeing"
	}
}

// SplitMinorEqually splits deltaMinor (positive or negative paise) across n members so the shares sum
// to deltaMinor to the exact paisa (e.g., -65000 / 3 = [-21667, -21667, -21666]).
func SplitMinorEqually(deltaMinor int64, memberCount int) []int64 {
	if memberCount <= 0 {
		memberCount = 1
	}
	n := int64(memberCount)
	base := deltaMinor / n
	rem := deltaMinor % n

	shares := make([]int64, memberCount)
	step := int64(1)
	if rem < 0 {
		step = -1
		rem = -rem
	}

	for i := 0; i < memberCount; i++ {
		shares[i] = base
		if int64(i) < rem {
			shares[i] += step
		}
	}
	return shares
}
