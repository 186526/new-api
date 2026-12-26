package billingexpr

import (
	"errors"
	"math"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/expr-lang/expr/ast"
	"github.com/expr-lang/expr/parser"
)

var errUnboundedPrice = errors.New("billing expression has no supported upper bound")

// BudgetQuota bounds all reachable tiers, including price changes triggered
// by time or request fields. Evaluating only the largest token count can miss
// a more expensive shorter tier. Unknown quantities fail closed when priced.
func BudgetQuota(snap *BillingSnapshot, input, output int) (int, error) {
	if snap == nil || snap.TaskUsageBilling || snap.GroupRatio < 0 || snap.QuotaPerUnit <= 0 || input < 0 || output < 0 {
		return 0, errUnboundedPrice
	}
	_, body := ParseExprVersion(snap.ExprString)
	tree, err := parser.Parse(body)
	if err != nil {
		return 0, err
	}
	used := UsedVarsByHash(snap.ExprString, snap.ExprHash)
	values := budgetValues{"len": float64(input), "image_count": dto.MaxImageN}
	for _, name := range []string{"p", "cr", "cc", "cc1h", "cc12h", "img", "img_cr", "ai"} {
		values[name] = float64(input)
	}
	// The settlement normalizer folds unpriced long cache writes into
	// ordinary cache writes, or into prompt tokens when those are unpriced.
	if !used["cc1h"] || !used["cc12h"] {
		if used["cc"] {
			values["cc"] *= 2
		} else {
			values["p"] *= 2
		}
	}
	if output > 0 {
		for _, name := range []string{"c", "img_o", "ao"} {
			values[name] = float64(output)
		}
	}
	cost := values.upper(tree.Node)
	if math.IsNaN(cost) || math.IsInf(cost, 0) || cost < 0 {
		return 0, errUnboundedPrice
	}
	return common.QuotaFromFloatStrict(math.Ceil(quotaConversion(cost, snap) * snap.GroupRatio))
}

type budgetValues map[string]float64

// Only non-negative, monotone arithmetic is accepted. NaN propagates an
// unsupported subexpression through every branch, including min and max.
func (v budgetValues) upper(node ast.Node) float64 {
	if number, ok := requestRuleNumber(node); ok && number >= 0 {
		return number
	}
	switch expr := node.(type) {
	case *ast.IdentifierNode:
		if value, ok := v[expr.Value]; ok {
			return value
		}
	case *ast.ConditionalNode:
		return math.Max(v.upper(expr.Exp1), v.upper(expr.Exp2))
	case *ast.BinaryNode:
		switch expr.Operator {
		case "+":
			return v.upper(expr.Left) + v.upper(expr.Right)
		case "*":
			return v.upper(expr.Left) * v.upper(expr.Right)
		case "/":
			if denominator, ok := requestRuleNumber(expr.Right); ok && denominator > 0 {
				return v.upper(expr.Left) / denominator
			}
		}
	case *ast.CallNode:
		if name, ok := expr.Callee.(*ast.IdentifierNode); ok {
			return v.call(name.Value, expr.Arguments)
		}
	case *ast.BuiltinNode:
		return v.call(expr.Name, expr.Arguments)
	}
	return math.NaN()
}

func (v budgetValues) call(name string, args []ast.Node) float64 {
	if len(args) == 1 {
		switch name {
		case "fixed":
			return v.upper(args[0]) * 1_000_000
		case "ceil":
			return math.Ceil(v.upper(args[0]))
		case "floor":
			return math.Floor(v.upper(args[0]))
		case "abs":
			return v.upper(args[0])
		}
	}
	if len(args) == 2 {
		switch name {
		case "tier":
			return v.upper(args[1])
		case "max":
			return math.Max(v.upper(args[0]), v.upper(args[1]))
		case "min":
			return math.Min(v.upper(args[0]), v.upper(args[1]))
		}
	}
	return math.NaN()
}
