package main

import (
	"math"
	"testing"
)

func TestRecipeIngredientMixedFractions(t *testing.T) {
	for _, line := range []string{"1 1/2 cups flour", "1\t1/2 cups flour", "1½ cups flour", "1 ½ cups flour"} {
		got := parseRecipeIngredientLine(line)
		if got.name != "flour" || got.quantity == nil || *got.quantity != 1.5 ||
			got.unit == nil || *got.unit != "cup" {
			t.Errorf("parse %q = %+v, want 1.5 cup flour", line, got)
		}
	}
}

func TestRecipeIngredientNamesPersist(t *testing.T) {
	repo := newTestRepository(t)
	recipe, err := repo.CreateRecipeForAccount(42, Recipe{
		Name:        "Dinner",
		Ingredients: []string{"1 1/2 cups hummus", "1 piece fish", "2 tomatoes", "3 carrots"},
	})
	if err != nil {
		t.Fatal(err)
	}
	items, err := repo.ListRecipeIngredientsForAccount(42, recipe.ID)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]float64{"hummus": 1.5, "fish": 1, "tomato": 2, "carrot": 3}
	for _, item := range items {
		name := item.Ingredient.Name
		if quantity, ok := want[name]; !ok || item.Quantity == nil || *item.Quantity != quantity {
			t.Errorf("unexpected ingredient: %+v", item)
		}
		delete(want, name)
	}
	if len(want) != 0 {
		t.Errorf("missing ingredients: %v", want)
	}
}

func TestParseRecipeIngredientLinesDeduplicatesAndCombines(t *testing.T) {
	tests := []struct {
		name        string
		lines       []string
		wantName    string
		wantAmount  float64
		wantUnit    string
		wantUnknown bool
		wantCount   int
	}{
		{
			name:      "empty input",
			lines:     []string{},
			wantCount: 0,
		},
		{
			name:       "skip empty lines",
			lines:      []string{" ", "", "1 cup flour"},
			wantName:   "flour",
			wantAmount: 1,
			wantUnit:   "cup",
			wantCount:  1,
		},
		{
			name:       "combine compatible units",
			lines:      []string{"1 kg flour", "500 g flour"},
			wantName:   "flour",
			wantAmount: 1.5,
			wantUnit:   "kg",
			wantCount:  1,
		},
		{
			name:        "incompatible units make amount unknown",
			lines:       []string{"2 cups sugar", "3 g sugar"},
			wantName:    "sugar",
			wantUnknown: true,
			wantCount:   1,
		},
		{
			name:        "unquantified duplicate makes amount unknown",
			lines:       []string{"flour", "1 kg flour"},
			wantName:    "flour",
			wantUnknown: true,
			wantCount:   1,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got := parseRecipeIngredientLines(test.lines)
			if len(got) != test.wantCount {
				t.Fatalf("parsed lines = %+v, want %d entries", got, test.wantCount)
			}
			if test.wantCount == 0 {
				return
			}
			if got[0].name != test.wantName {
				t.Fatalf("ingredient name = %q, want %q", got[0].name, test.wantName)
			}
			if test.wantUnknown {
				if got[0].quantity != nil || got[0].unit != nil {
					t.Fatalf("unknown duplicate amount = %+v, want nil quantity and unit", got[0])
				}
				return
			}
			if got[0].quantity == nil || math.Abs(*got[0].quantity-test.wantAmount) > 1e-9 ||
				got[0].unit == nil || *got[0].unit != test.wantUnit {
				t.Fatalf("parsed ingredient = %+v, want %g %s %s", got[0], test.wantAmount, test.wantUnit, test.wantName)
			}
		})
	}
}

func TestParseRecipeIngredientLineFallbackAndUnits(t *testing.T) {
	tests := []struct {
		name         string
		line         string
		wantName     string
		wantQuantity *float64
		wantUnit     *string
	}{
		{name: "unsupported unit leaves amount unknown", line: "2 mg salt", wantName: "salt"},
		{name: "number without unit defaults to piece", line: "3 tomatoes", wantName: "tomato", wantQuantity: floatPointer(3), wantUnit: stringPointer("piece")},
		{name: "recognized modifier and parenthetical cleanup", line: "1 cup fresh chopped tomatoes (ripe), to taste", wantName: "tomato", wantQuantity: floatPointer(1), wantUnit: stringPointer("cup")},
		{name: "unit without ingredient falls back to original", line: "2 cups", wantName: "2 cups"},
		{name: "non-amount text is treated as ingredient name", line: "Fresh basil, chopped", wantName: "basil"},
		{name: "amount prefix boundary avoids partial unit", line: "2 cupsful flour", wantName: "cupsful flour", wantQuantity: floatPointer(2), wantUnit: stringPointer("piece")},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got := parseRecipeIngredientLine(test.line)
			if got.name != test.wantName {
				t.Fatalf("name = %q, want %q", got.name, test.wantName)
			}
			if test.wantQuantity == nil {
				if got.quantity != nil || got.unit != nil {
					t.Fatalf("parsed value = %+v, want unknown quantity and unit", got)
				}
			} else if got.quantity == nil || math.Abs(*got.quantity-*test.wantQuantity) > 1e-9 {
				t.Fatalf("quantity = %v, want %v", got.quantity, *test.wantQuantity)
			}
			if test.wantUnit != nil && (got.unit == nil || *got.unit != *test.wantUnit) {
				t.Fatalf("unit = %v, want %q", got.unit, *test.wantUnit)
			}
		})
	}
}

func TestParseIngredientAmountFractionsWordsAndInvalidValues(t *testing.T) {
	tests := []struct {
		input string
		want  float64
		valid bool
	}{
		{input: "¼", want: .25, valid: true},
		{input: "2½", want: 2.5, valid: true},
		{input: "2 1/2", want: 2.5, valid: true},
		{input: "3/4", want: .75, valid: true},
		{input: "one", want: 1, valid: true},
		{input: "TEN", want: 10, valid: true},
		{input: "1/0", valid: false},
		{input: "1/2/3", valid: false},
		{input: "nope", valid: false},
	}

	for _, test := range tests {
		t.Run(test.input, func(t *testing.T) {
			got, valid := parseIngredientAmount(test.input)
			if valid != test.valid {
				t.Fatalf("parseIngredientAmount(%q) valid = %v, want %v", test.input, valid, test.valid)
			}
			if valid && math.Abs(got-test.want) > 1e-9 {
				t.Fatalf("parseIngredientAmount(%q) = %g, want %g", test.input, got, test.want)
			}
		})
	}
}
