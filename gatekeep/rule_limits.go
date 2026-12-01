package gatekeep

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/expr-lang/expr"
	"github.com/expr-lang/expr/ast"
	"github.com/expr-lang/expr/conf"
	"github.com/expr-lang/expr/file"
	"github.com/expr-lang/expr/parser"
	"github.com/expr-lang/expr/vm"
)

const (
	MaxRules           = 50
	MaxExpressionBytes = 8 * 1024
	MaxExpressionNodes = 1024
	MaxPredicateDepth  = 2
	RuleMemoryBudget   = 100_000
)

var ruleBuiltins = []string{
	"abs", "all", "any", "count", "date", "duration", "filter", "float", "int",
	"len", "lower", "map", "none", "one", "trim", "upper",
}

var inputFieldsByPath = func() map[string]InputField {
	fields := make(map[string]InputField)
	for _, field := range InputFields() {
		fields[field.Path] = field
	}
	return fields
}()

func compileExpression(source string) (*vm.Program, []string, error) {
	if len(source) > MaxExpressionBytes {
		return nil, nil, fmt.Errorf("expression exceeds %d bytes", MaxExpressionBytes)
	}
	cfg := conf.CreateNew()
	cfg.MaxNodes = MaxExpressionNodes
	tree, err := parser.ParseWithConfig(source, cfg)
	if err != nil {
		return nil, nil, err
	}
	inputs := make(map[string]struct{})
	if err := inspectExpression(tree.Node, 0, inputs); err != nil {
		var located *file.Error
		if errors.As(err, &located) {
			// Bind adds source context to the existing error in place.
			_ = located.Bind(tree.Source)
		}
		return nil, nil, err
	}
	options := []expr.Option{expr.Env(Input{}), expr.AsBool(), expr.WarnOnAny(), expr.MaxNodes(MaxExpressionNodes), expr.DisableAllBuiltins(), expr.Optimize(false)}
	for _, name := range ruleBuiltins {
		if name != "duration" {
			options = append(options, expr.EnableBuiltin(name))
		}
	}
	options = append(options, expr.Function("duration", func(args ...any) (any, error) {
		value, ok := args[0].(string)
		if !ok {
			return nil, errInvalidDuration
		}
		return parseRuleDuration(value)
	}, new(func(string) time.Duration)))
	program, err := expr.Compile(source, options...)
	if err != nil {
		var located *file.Error
		if !errors.As(err, &located) {
			err = (&file.Error{Location: tree.Node.Location(), Message: err.Error()}).Bind(tree.Source)
		}
	}
	if err != nil {
		return nil, nil, err
	}
	return program, slices.Sorted(maps.Keys(inputs)), nil
}

func inspectExpression(node ast.Node, depth int, inputs map[string]struct{}) error {
	if node == nil {
		return nil
	}
	reject := func(message string) error {
		return &file.Error{Location: node.Location(), Message: message}
	}
	visit := func(children ...ast.Node) error {
		for _, child := range children {
			if err := inspectExpression(child, depth, inputs); err != nil {
				return err
			}
		}
		return nil
	}
	switch n := node.(type) {
	case *ast.NilNode, *ast.IntegerNode, *ast.FloatNode, *ast.BoolNode, *ast.StringNode, *ast.PointerNode:
		return nil
	case *ast.IdentifierNode:
		if n.Value == "available" || n.Value == "$env" {
			return reject("use available with a literal documented field path")
		}
		addInput(inputs, n.Value)
	case *ast.UnaryNode:
		return visit(n.Node)
	case *ast.BinaryNode:
		if n.Operator == ".." {
			return reject("ranges are unavailable in Gatekeep rules")
		}
		if n.Operator == "matches" {
			if _, ok := n.Right.(*ast.StringNode); !ok {
				return reject("regular expressions must be string literals")
			}
		}
		return visit(n.Left, n.Right)
	case *ast.ChainNode:
		return visit(n.Node)
	case *ast.MemberNode:
		if n.Method {
			return reject("method calls are unavailable in Gatekeep rules")
		}
		if base, ok := n.Node.(*ast.IdentifierNode); ok {
			if base.Value == "available" {
				property, literal := n.Property.(*ast.StringNode)
				if !literal {
					return reject("use a literal field name with available")
				}
				if _, exists := inputFieldsByPath[property.Value]; !exists || property.Value == "available" {
					return reject(fmt.Sprintf("unknown input field %q", property.Value))
				}
				addInput(inputs, property.Value)
				return nil
			}
			if base.Value == "user" || base.Value == "member" {
				if property, literal := n.Property.(*ast.StringNode); literal {
					return reject(fmt.Sprintf("unknown input field %q", base.Value+"."+property.Value))
				}
				return reject(fmt.Sprintf("unknown input %q", base.Value))
			}
		}
		return visit(n.Node, n.Property)
	case *ast.SliceNode:
		return visit(n.Node, n.From, n.To)
	case *ast.BuiltinNode:
		if !slices.Contains(ruleBuiltins, n.Name) {
			return reject(fmt.Sprintf("builtin %q is unavailable in Gatekeep rules", n.Name))
		}
		if n.Name == "duration" && len(n.Arguments) == 1 {
			if literal, ok := n.Arguments[0].(*ast.StringNode); ok {
				if _, err := parseRuleDuration(literal.Value); err != nil {
					return &file.Error{Location: literal.Location(), Message: err.Error()}
				}
			}
		}
		return visit(n.Arguments...)
	case *ast.CallNode:
		return reject("function is unavailable in Gatekeep rules")
	case *ast.PredicateNode:
		if depth >= MaxPredicateDepth {
			return reject(fmt.Sprintf("collection predicates may be nested at most %d levels", MaxPredicateDepth))
		}
		return inspectExpression(n.Node, depth+1, inputs)
	case *ast.ConditionalNode:
		return visit(n.Cond, n.Exp1, n.Exp2)
	case *ast.ArrayNode:
		return visit(n.Nodes...)
	default:
		return reject("expression form is unavailable in Gatekeep rules")
	}
	return nil
}

func addInput(inputs map[string]struct{}, name string) {
	if _, exists := inputFieldsByPath[name]; exists {
		inputs[name] = struct{}{}
	}
}

func (r compiledRule) run(input Input) (bool, error) {
	machine := vm.VM{MemoryBudget: RuleMemoryBudget}
	result, err := machine.Run(r.program, input)
	if err != nil {
		return false, err
	}
	matched, ok := result.(bool)
	if !ok {
		return false, errors.New("expression did not return a boolean")
	}
	return matched, nil
}
