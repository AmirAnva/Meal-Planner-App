package main

import (
	"encoding/json"
	"errors"
	"html"
	"math"
	"regexp"
	"strconv"
	"strings"
)

var (
	errImportJSON   = errors.New("invalid recipe JSON")
	errImportRecipe = errors.New("recipe must include a name, ingredients, and instructions")
	prepDuration    = regexp.MustCompile(`^P(?:(\d+)D)?(?:T(?:(\d+)H)?(?:(\d+)M)?(?:(\d+)S)?)?$`)
	htmlComment     = regexp.MustCompile(`(?s)<!--.*?-->`)
	htmlScript      = regexp.MustCompile(`(?is)<script\b([^>]*)>(.*?)</script\s*>`)
	jsonLDType      = regexp.MustCompile(`(?i)\s+type\s*=\s*(?:"application/ld\+json"|'application/ld\+json'|application/ld\+json(?:\s|$))`)
	pageNoise       = regexp.MustCompile(`(?is)<(?:style|nav|header|footer|aside|noscript|svg)\b[^>]*>.*?</(?:style|nav|header|footer|aside|noscript|svg)\s*>`)
	htmlTag         = regexp.MustCompile(`(?is)</?[a-z][a-z0-9:-]*(?:\s[^<>]*?)?\s*/?>`)
)

func parseRecipeDraft(data []byte) (*Recipe, error) {
	var value any
	if err := json.Unmarshal(data, &value); err != nil {
		return nil, errImportJSON
	}
	if draft := findSchemaRecipe(value); draft != nil {
		return draft, nil
	}
	if fields, ok := value.(map[string]any); ok {
		return normalizeRecipeDraft(fields)
	}
	return nil, errImportRecipe
}

// JSON-LD pages commonly place the recipe among other entities in an @graph.
func findSchemaRecipe(value any) *Recipe {
	switch node := value.(type) {
	case []any:
		for _, item := range node {
			if recipe := findSchemaRecipe(item); recipe != nil {
				return recipe
			}
		}
	case map[string]any:
		for _, kind := range importLines(node["@type"], false) {
			if kind == "Recipe" || kind == "https://schema.org/Recipe" || kind == "http://schema.org/Recipe" {
				if recipe, err := normalizeRecipeDraft(node); err == nil {
					return recipe
				}
				break
			}
		}
		if recipe := findSchemaRecipe(node["@graph"]); recipe != nil {
			return recipe
		}
		return findSchemaRecipe(node["mainEntity"])
	}
	return nil
}

func importString(value any) string {
	s, _ := value.(string)
	return strings.TrimSpace(html.UnescapeString(htmlTag.ReplaceAllString(s, " ")))
}

func importField(fields map[string]any, names ...string) any {
	for _, name := range names {
		if value := fields[name]; value != nil {
			return value
		}
	}
	return nil
}

// HowToSection and ItemList can nest steps. Ingredient objects may supply a
// name with a quantity and unit or display text.
func importLines(value any, ingredient bool) []string {
	switch item := value.(type) {
	case string:
		var lines []string
		for _, line := range strings.Split(importString(item), "\n") {
			if line = strings.TrimSpace(line); line != "" {
				lines = append(lines, line)
			}
		}
		return lines
	case []any:
		var lines []string
		for _, entry := range item {
			lines = append(lines, importLines(entry, ingredient)...)
		}
		return lines
	case map[string]any:
		if nested := importField(item, "itemListElement", "steps", "item"); nested != nil {
			return importLines(nested, ingredient)
		}
		if text := importField(item, "text", "description"); text != nil {
			return importLines(text, ingredient)
		}
		name := importString(importField(item, "name", "ingredient"))
		if ingredient && name != "" {
			var quantity string
			switch amount := importField(item, "quantity", "value", "amount").(type) {
			case float64:
				quantity = strconv.FormatFloat(amount, 'f', -1, 64)
			case string:
				quantity = importString(amount)
			}
			unit := importString(importField(item, "unit", "unitText"))
			return []string{strings.Join(strings.Fields(quantity+" "+unit+" "+name), " ")}
		}
		return importLines(name, ingredient)
	}
	return nil
}

func importPrepMinutes(value any) *int {
	switch v := value.(type) {
	case float64:
		if v >= 0 && v <= math.MaxInt32 && v == math.Trunc(v) {
			minutes := int(v)
			return &minutes
		}
	case string:
		matches := prepDuration.FindStringSubmatch(strings.TrimSpace(v))
		if matches != nil {
			total := 0
			scales := []int{1440, 60, 1}
			for i, part := range matches[1:] {
				if part == "" {
					continue
				}
				n, err := strconv.ParseUint(part, 10, 20)
				if err != nil {
					return nil
				}
				if i == 3 {
					total += (int(n) + 59) / 60
				} else {
					total += int(n) * scales[i]
				}
			}
			return &total
		}
	}
	return nil
}

func normalizeRecipeDraft(fields map[string]any) (*Recipe, error) {
	ingredientSource := importField(fields, "recipeIngredient", "ingredients")
	draft := &Recipe{
		Name:            importString(fields["name"]),
		Description:     importString(fields["description"]),
		Ingredients:     importLines(ingredientSource, true),
		Instructions:    importLines(importField(fields, "recipeInstructions", "instructions"), false),
		PrepTimeMinutes: importPrepMinutes(importField(fields, "prep_time_minutes", "prepTime")),
		Category:        strings.Join(importLines(importField(fields, "category", "recipeCategory"), false), ", "),
		Tags:            strings.Join(importLines(importField(fields, "tags", "keywords"), false), ", "),
		Dietary:         importString(fields["dietary"]),
		Difficulty:      RecipeDifficulty(importString(fields["difficulty"])),
	}
	if items, ok := fields["structured_ingredients"].([]any); ok && len(items) > 0 {
		raw, err := json.Marshal(items)
		if err != nil || json.Unmarshal(raw, &draft.StructuredIngredients) != nil {
			return nil, errImportJSON
		}
		draft.prepareStructuredIngredients()
	}
	if draft.Name == "" || len(draft.Ingredients) == 0 || len(draft.Instructions) == 0 {
		return nil, errImportRecipe
	}
	if draft.StructuredIngredients == nil {
		draft.StructuredIngredients = structuredImportIngredients(ingredientSource, draft.Ingredients)
	}
	if err := draft.Validate(); err != nil {
		return nil, err
	}
	return draft, nil
}

func structuredImportIngredients(source any, lines []string) []RecipeIngredientInput {
	values, list := source.([]any)
	if !list {
		values = []any{source}
	}
	items := make([]RecipeIngredientInput, 0, len(lines))
	seen := make(map[string]bool, len(lines))
	for _, value := range values {
		for _, item := range importIngredientInputs(value) {
			name := strings.ToLower(item.Name)
			if item.Quantity <= 0 || math.IsNaN(item.Quantity) || math.IsInf(item.Quantity, 0) ||
				name == "" || seen[name] || len(item.Name) > 120 || item.Unit == "" || len(item.Unit) > 30 {
				return nil
			}
			seen[name] = true
			items = append(items, item)
		}
	}
	if len(items) != len(lines) {
		return nil
	}
	return items
}

func importIngredientInputs(value any) []RecipeIngredientInput {
	if item, ok := value.(map[string]any); ok {
		name := importString(importField(item, "name", "ingredient"))
		unit := importString(importField(item, "unit", "unitText"))
		var quantity float64
		switch amount := importField(item, "quantity", "value", "amount").(type) {
		case float64:
			quantity = amount
		case string:
			quantity, _ = parseIngredientAmount(strings.TrimSpace(amount))
		}
		if quantity > 0 && name != "" && unit != "" {
			if alias, canonical, found := takeIngredientUnit(strings.ToLower(unit), ingredientUnitAliases); found && len(alias) == len(unit) {
				unit = canonical
			}
			return []RecipeIngredientInput{{Name: name, Unit: unit, Quantity: quantity}}
		}
	}
	var items []RecipeIngredientInput
	for _, line := range importLines(value, true) {
		item := parseRecipeIngredientLine(line)
		if item.quantity == nil || item.unit == nil {
			return nil
		}
		items = append(items, RecipeIngredientInput{Name: item.name, Quantity: *item.quantity, Unit: *item.unit})
	}
	return items
}

func extractRecipePage(page string) (*Recipe, string) {
	page = htmlComment.ReplaceAllString(page, "")
	for _, script := range htmlScript.FindAllStringSubmatch(page, -1) {
		if !jsonLDType.MatchString(script[1]) {
			continue
		}
		var value any
		if json.Unmarshal([]byte(script[2]), &value) == nil {
			if recipe := findSchemaRecipe(value); recipe != nil {
				return recipe, ""
			}
		}
	}
	page = htmlScript.ReplaceAllString(page, "")
	page = pageNoise.ReplaceAllString(page, "")
	page = htmlTag.ReplaceAllString(page, "\n")
	page = html.UnescapeString(page)
	var lines []string
	for _, line := range strings.Split(page, "\n") {
		if line = strings.Join(strings.Fields(line), " "); line != "" {
			lines = append(lines, line)
		}
	}
	return nil, strings.Join(lines, "\n")
}
