package html

import "strings"

// AttributeEntityEncodingFromTo specifies a pair of strings used during
// HTML attribute value encoding.
type AttributeEntityEncodingFromTo struct {
	From string
	To   string
}

// fromTextToEntities is applied when emitting attribute values: literal
// characters are replaced with their HTML entity form.
var fromTextToEntities = []AttributeEntityEncodingFromTo{
	{
		From: "\"",
		To:   "&quot;",
	},
}

func (a *Attribute) Dump(indent int) string {
	var builder strings.Builder
	indentStr := indentConfig.GetIndent()

	for range indent {
		builder.WriteString(indentStr)
	}

	if a.Value == "" {
		return builder.String() + a.Key
	}

	val := a.Value

	for _, encoding := range fromTextToEntities {
		val = strings.ReplaceAll(val, encoding.From, encoding.To)
	}

	return builder.String() + a.Key + "=\"" + val + "\""
}

// IndentConfig controls how the formatter emits indentation.
type IndentConfig struct {
	SpaceIndent             bool
	IndentSize              int
	TwigBlockIndentChildren bool
}

// DefaultIndentConfig creates a default indentation config with spaces.
func DefaultIndentConfig() IndentConfig {
	return IndentConfig{
		SpaceIndent:             true,
		IndentSize:              4,
		TwigBlockIndentChildren: true,
	}
}

// GetIndent returns the indentation string based on configuration.
func (c IndentConfig) GetIndent() string {
	if c.SpaceIndent {
		return strings.Repeat(" ", c.IndentSize)
	}
	return "\t"
}

var indentConfig = DefaultIndentConfig()

// SetIndentConfig updates the global indentation configuration.
//
// Deprecated: use ConfiguredNodeList or pass a Formatter explicitly. The
// global is retained for backward compatibility with existing callers but
// is not safe across concurrent parses with different configurations.
func SetIndentConfig(config IndentConfig) {
	indentConfig = config
}

// Dump renders the nodes with the stored configuration. It temporarily
// swaps the package-level indentConfig so the per-node Dump methods pick
// it up; callers running concurrent parses with different configurations
// should serialize their Dump calls or migrate to an explicit Formatter
// (not yet exposed).
func (cnl ConfiguredNodeList) Dump(indent int) string {
	oldConfig := indentConfig
	SetIndentConfig(cnl.Config)
	defer SetIndentConfig(oldConfig)
	return cnl.Nodes.Dump(indent)
}

func (nodeList NodeList) Dump(indent int) string {
	var builder strings.Builder
	for i, node := range nodeList {
		if _, ok := node.(*CommentNode); ok {
			builder.WriteString(node.Dump(indent))
			builder.WriteString("\n")
			continue
		}
		nodeOut := node.Dump(indent)
		if i > 0 {
			// Add newline between non-comment nodes if not first
			if _, ok := nodeList[i-1].(*CommentNode); !ok {
				// Skip the separator when either side already supplies a
				// newline at the boundary — the previous node's output
				// ending with "\n" (e.g. a RawNode whose source text
				// ended at a line break), or the next node's output
				// starting with "\n". Without this, parse → format →
				// parse → format adds one newline per pass at that
				// boundary, which surfaces on CSV/XML export templates
				// that emit one record per line via "{#- -#}" between
				// text segments.
				prev := builder.String()
				if !strings.HasSuffix(prev, "\n") && !strings.HasPrefix(nodeOut, "\n") {
					builder.WriteString("\n")
				}

				// Add extra newline between template elements
				if isTemplateElement(node) && isTemplateElement(nodeList[i-1]) {
					builder.WriteString("\n")
				}
			}
		}
		builder.WriteString(nodeOut)
	}

	// Remove trailing newlines
	result := builder.String()
	if len(nodeList) > 0 {
		result = strings.TrimRight(result, "\n")
		// Only add ending newline if the original string had at least one
		if strings.HasSuffix(builder.String(), "\n") {
			result += "\n"
		}
	}

	return result
}

// blockHasInlineMixedContent reports whether a TwigBlockNode's body is
// inline-mixed: at least one RawNode carries non-whitespace text and all
// children are inline types. This is the JS/CSS-in-{% block %} case where
// flowing children as-is is correct; inserting blank lines between them
// (the default block-content formatting) would compound on every pass.
func blockHasInlineMixedContent(children NodeList) bool {
	if len(children) == 0 {
		return false
	}
	hasMeaningfulRaw := false
	for _, c := range children {
		switch n := c.(type) {
		case *RawNode:
			if strings.TrimSpace(n.Text) != "" {
				hasMeaningfulRaw = true
			}
		case *TemplateExpressionNode, *CommentNode, *TwigCommentNode:
			// inline
		default:
			return false
		}
	}
	return hasMeaningfulRaw
}

// isStructuredChild reports whether a node's Dump output starts with its
// own indent prefix (vs. an inline value like {{ x }} or <span> text).
// Used by the <p>-children formatter to avoid double-counting whitespace
// when a preceding RawNode already supplies it.
func isStructuredChild(n Node) bool {
	switch n.(type) {
	case *TwigBlockNode, *TwigIfNode, *TwigGenericBlockNode,
		*TwigStandaloneTagNode, *TwigVerbatimNode, *TwigCommentNode,
		*ParentNode, *CommentNode:
		return true
	}
	return false
}

// whitespacePreservingTags lists elements whose rendered output depends on
// the literal whitespace of their content (per HTML's white-space rules).
// The formatter must emit their children byte-for-byte instead of
// re-indenting or re-flowing them.
var whitespacePreservingTags = map[string]bool{
	"pre":      true,
	"textarea": true,
}

// dumpVerbatim renders nodes without inserting or removing any whitespace.
// Used for the contents of whitespace-preserving elements like <pre>, where
// re-indenting would change what the browser displays. Nested elements are
// emitted inline (attributes on one line) and their children recurse in
// verbatim mode too.
func dumpVerbatim(builder *strings.Builder, nodes NodeList) {
	for _, node := range nodes {
		switch n := node.(type) {
		case *ElementNode:
			builder.WriteString("<")
			builder.WriteString(n.Tag)
			for _, attr := range n.Attributes {
				builder.WriteString(" ")
				builder.WriteString(attr.Dump(0))
			}
			if n.SelfClosing {
				builder.WriteString("/>")
				continue
			}
			builder.WriteString(">")
			dumpVerbatim(builder, n.Children)
			if !n.Unclosed {
				builder.WriteString("</")
				builder.WriteString(n.Tag)
				builder.WriteString(">")
			}
		case *TwigIfNode:
			for i, br := range n.Branches {
				builder.WriteString(openStmt(br.Trim.Left))
				if i == 0 {
					builder.WriteString(" if ")
					builder.WriteString(br.Condition)
					builder.WriteString(" ")
				} else {
					builder.WriteString(" elseif ")
					builder.WriteString(br.Condition)
					builder.WriteString(" ")
				}
				builder.WriteString(closeStmt(br.Trim.Right))
				dumpVerbatim(builder, br.Body)
			}
			if len(n.ElseChildren) > 0 {
				builder.WriteString(openStmt(n.ElseTrim.Left))
				builder.WriteString(" else ")
				builder.WriteString(closeStmt(n.ElseTrim.Right))
				dumpVerbatim(builder, n.ElseChildren)
			}
			builder.WriteString(openStmt(n.EndTrim.Left))
			builder.WriteString(" endif ")
			builder.WriteString(closeStmt(n.EndTrim.Right))
		case *TwigBlockNode:
			builder.WriteString(openStmt(n.OpenTrim.Left))
			builder.WriteString(" block ")
			builder.WriteString(n.Name)
			builder.WriteString(" ")
			builder.WriteString(closeStmt(n.OpenTrim.Right))
			dumpVerbatim(builder, n.Children)
			builder.WriteString(openStmt(n.CloseTrim.Left))
			builder.WriteString(" endblock ")
			builder.WriteString(closeStmt(n.CloseTrim.Right))
		case *TwigGenericBlockNode:
			builder.WriteString(openStmt(n.OpenTrim.Left))
			builder.WriteString(" ")
			builder.WriteString(n.Name)
			if n.Args != "" {
				builder.WriteString(" ")
				builder.WriteString(n.Args)
			}
			builder.WriteString(" ")
			builder.WriteString(closeStmt(n.OpenTrim.Right))
			dumpVerbatim(builder, n.Body)
			if len(n.Else) > 0 {
				builder.WriteString(openStmt(n.ElseTrim.Left))
				builder.WriteString(" else ")
				builder.WriteString(closeStmt(n.ElseTrim.Right))
				dumpVerbatim(builder, n.Else)
			}
			builder.WriteString(openStmt(n.CloseTrim.Left))
			builder.WriteString(" ")
			builder.WriteString(n.EndTag)
			builder.WriteString(" ")
			builder.WriteString(closeStmt(n.CloseTrim.Right))
		default:
			builder.WriteString(node.Dump(0))
		}
	}
}

func isTemplateElement(node Node) bool {
	if elem, ok := node.(*ElementNode); ok {
		return elem.Tag == "template"
	}
	// Also consider twig blocks as template elements for spacing purposes
	if _, ok := node.(*TwigBlockNode); ok {
		return true
	}
	return false
}

func (r *RawNode) Dump(indent int) string {
	return r.Text
}

func (c *CommentNode) Dump(indent int) string {
	var builder strings.Builder
	indentStr := indentConfig.GetIndent()
	for range indent {
		builder.WriteString(indentStr)
	}

	builder.WriteString("<!-- ")
	builder.WriteString(c.Text)
	builder.WriteString(" -->")

	return builder.String()
}

func (t *TemplateExpressionNode) Dump(indent int) string {
	return openExpr(t.Trim.Left) + t.Expression + closeExpr(t.Trim.Right)
}

// Dump renders an HTML element with attributes, children, and end tag.
//
//nolint:gocyclo // formatter has many small special cases for <p>, long template expressions, etc.
func (e *ElementNode) Dump(indent int) string {
	var builder strings.Builder
	indentStr := indentConfig.GetIndent()

	// Add initial indentation
	for range indent {
		builder.WriteString(indentStr)
	}

	builder.WriteString("<")
	builder.WriteString(e.Tag)

	attributesDidNewLine := false

	// Add attributes
	if len(e.Attributes) > 0 {
		if len(e.Attributes) == 1 {
			attributeStr := e.Attributes[0].Dump(indent + 1)
			_, isIfNode := e.Attributes[0].(*TwigIfNode)

			if len(attributeStr) > 80 || isIfNode {
				builder.WriteString("\n")
				builder.WriteString(attributeStr)
				builder.WriteString("\n")
				attributesDidNewLine = true
			} else {
				if !isIfNode {
					attributeStr = e.Attributes[0].Dump(0)
				}
				builder.WriteString(" ")
				builder.WriteString(attributeStr)
			}
		} else {
			for _, attr := range e.Attributes {
				builder.WriteString("\n")
				attributesDidNewLine = true
				builder.WriteString(attr.Dump(indent + 1))
			}
			builder.WriteString("\n")
		}
	}

	if attributesDidNewLine {
		for range indent {
			builder.WriteString(indentStr)
		}
	}

	// Handle self-closing tags
	if e.SelfClosing {
		builder.WriteString("/>")
		return builder.String()
	}

	builder.WriteString(">")

	// Handle children
	if len(e.Children) > 0 {
		// Whitespace-preserving elements (<pre>, <textarea>): emit the
		// content byte-for-byte — any re-indentation would show up in the
		// rendered page.
		if whitespacePreservingTags[strings.ToLower(e.Tag)] {
			dumpVerbatim(&builder, e.Children)
			if !e.Unclosed {
				builder.WriteString("</")
				builder.WriteString(e.Tag)
				builder.WriteString(">")
			}
			return builder.String()
		}
		// Preserve on p tag the formatting
		if e.Tag == "p" {
			hasLongTemplateExpression := false
			for _, child := range e.Children {
				if tplExpr, ok := child.(*TemplateExpressionNode); ok {
					if len(tplExpr.Dump(0)) > 30 {
						hasLongTemplateExpression = true
						break
					}
				}
			}

			if hasLongTemplateExpression {
				builder.WriteString("\n")
				for _, child := range e.Children {
					if _, ok := child.(*TemplateExpressionNode); ok {
						for j := 0; j < indent+1; j++ {
							builder.WriteString(indentStr)
						}
						builder.WriteString(child.Dump(indent + 1))
						builder.WriteString("\n")
					} else if raw, ok := child.(*RawNode); ok {
						trimmed := strings.TrimSpace(raw.Text)
						if trimmed != "" {
							for j := 0; j < indent+1; j++ {
								builder.WriteString(indentStr)
							}
							builder.WriteString(trimmed)
							builder.WriteString("\n")
						}
					} else {
						builder.WriteString(child.Dump(indent + 1))
					}
				}
				for range indent {
					builder.WriteString(indentStr)
				}
			} else {
				for _, child := range e.Children {
					// When a Twig structural child (it emits its own indent
					// prefix) follows a RawNode whose tail is line-leading
					// whitespace, drop that whitespace so the two don't
					// compound on each format pass.
					if isStructuredChild(child) {
						trimmed := strings.TrimRight(builder.String(), " \t")
						builder.Reset()
						builder.WriteString(trimmed)
					}
					// Inline HTML elements inside <p> are phrasing content;
					// render at indent 0 so their leading indent doesn't pile
					// on top of either an existing RawNode whitespace prefix
					// or <p>'s own leading indent on the same line.
					if _, ok := child.(*ElementNode); ok {
						builder.WriteString(child.Dump(0))
						continue
					}
					builder.WriteString(child.Dump(indent))
				}
			}
		} else {
			// Special case: if all children are text/comments/template expressions, keep them on same line
			allSimpleNodes := true
			hasLongTemplateExpression := false
			multipleTemplateExpressions := 0
			multipleShortTemplateExpressions := false

			// Count template expressions and check for long ones
			for _, child := range e.Children {
				if tplExpr, ok := child.(*TemplateExpressionNode); ok {
					multipleTemplateExpressions++
					if len(tplExpr.Dump(0)) > 30 {
						hasLongTemplateExpression = true
					}
				} else if _, ok := child.(*RawNode); !ok {
					if _, ok := child.(*CommentNode); !ok {
						allSimpleNodes = false
						break
					}
				}
			}

			// Special case: if we have a single RawNode child with structured content,
			// treat it as complex content that needs proper indentation
			if allSimpleNodes && len(e.Children) == 1 {
				if rawChild, ok := e.Children[0].(*RawNode); ok {
					if strings.Contains(rawChild.Text, "\n") {
						// Check if the content has meaningful indentation structure
						lines := strings.Split(rawChild.Text, "\n")
						hasIndentedContent := false
						for _, line := range lines {
							trimmed := strings.TrimLeft(line, " \t")
							if trimmed != "" && len(line) > len(trimmed) {
								hasIndentedContent = true
								break
							}
						}
						if hasIndentedContent {
							allSimpleNodes = false
						}
					}
				}
			}

			// Check if we have multiple short template expressions
			if multipleTemplateExpressions > 1 && !hasLongTemplateExpression {
				// Check if they're short enough to stay on one line
				totalLength := 0
				for _, child := range e.Children {
					if tplExpr, ok := child.(*TemplateExpressionNode); ok {
						totalLength += len(tplExpr.Dump(indent + 1))
					}
				}
				// If the combined length is short, keep them on the same line
				if totalLength <= 100 {
					multipleShortTemplateExpressions = true
				}
			}

			if allSimpleNodes {
				// Format based on content
				if hasLongTemplateExpression || (multipleTemplateExpressions > 1 && !multipleShortTemplateExpressions) {
					// For template expressions that are long or multiple long ones, add nice formatting
					builder.WriteString("\n")
					for _, child := range e.Children {
						if _, ok := child.(*TemplateExpressionNode); ok {
							for j := 0; j < indent+1; j++ {
								builder.WriteString(indentStr)
							}
							builder.WriteString(child.Dump(indent + 1))
							builder.WriteString("\n")
						} else if raw, ok := child.(*RawNode); ok {
							trimmed := strings.TrimSpace(raw.Text)
							if trimmed != "" {
								for j := 0; j < indent+1; j++ {
									builder.WriteString(indentStr)
								}
								builder.WriteString(trimmed)
								builder.WriteString("\n")
							}
						} else {
							builder.WriteString(child.Dump(indent + 1))
						}
					}
					for range indent {
						builder.WriteString(indentStr)
					}
				} else {
					// For simple content, keep on the same line
					for _, child := range e.Children {
						builder.WriteString(child.Dump(indent))
					}
				}
			} else {
				// For complex nodes, format with proper indentation
				var nonEmptyChildren NodeList
				for _, child := range e.Children {
					if raw, ok := child.(*RawNode); ok {
						if strings.TrimSpace(raw.Text) != "" {
							nonEmptyChildren = append(nonEmptyChildren, raw)
						}
					} else {
						nonEmptyChildren = append(nonEmptyChildren, child)
					}
				}

				// Check for template elements and add extra newlines between them
				for i, child := range nonEmptyChildren {
					builder.WriteString("\n")

					// Add an extra newline between template elements
					if i > 0 && isTemplateElement(child) && isTemplateElement(nonEmptyChildren[i-1]) {
						builder.WriteString("\n")
					}

					if elementChild, ok := child.(*ElementNode); ok {
						builder.WriteString(elementChild.Dump(indent + 1))
					} else if twigBlockChild, ok := child.(*TwigBlockNode); ok {
						builder.WriteString(twigBlockChild.Dump(indent + 1))
					} else if rawChild, ok := child.(*RawNode); ok {
						// Special handling for RawNode with newlines
						if strings.Contains(rawChild.Text, "\n") {
							// Re-indent multi-line raw content
							lines := strings.Split(rawChild.Text, "\n")
							var contentLines []string

							// Extract non-empty content lines
							for _, line := range lines {
								trimmed := strings.TrimLeft(line, " \t")
								if trimmed != "" {
									contentLines = append(contentLines, trimmed)
								}
							}

							// Output content lines with proper indentation
							for idx, trimmed := range contentLines {
								for j := 0; j < indent+1; j++ {
									builder.WriteString(indentStr)
								}
								builder.WriteString(trimmed)
								if idx < len(contentLines)-1 {
									builder.WriteString("\n")
								}
							}
						} else {
							// Single line content, use original logic
							for j := 0; j < indent+1; j++ {
								builder.WriteString(indentStr)
							}
							builder.WriteString(strings.TrimSpace(child.Dump(indent + 1)))
						}
					} else {
						for j := 0; j < indent+1; j++ {
							builder.WriteString(indentStr)
						}
						builder.WriteString(strings.TrimSpace(child.Dump(indent + 1)))
					}
				}
				builder.WriteString("\n")
				for range indent {
					builder.WriteString(indentStr)
				}
			}
		}
	}

	if !e.Unclosed {
		builder.WriteString("</")
		builder.WriteString(e.Tag)
		builder.WriteString(">")
	}
	return builder.String()
}

func (t *TwigBlockNode) Dump(indent int) string {
	var builder strings.Builder
	indentStr := indentConfig.GetIndent()
	for range indent {
		builder.WriteString(indentStr)
	}
	builder.WriteString(openStmt(t.OpenTrim.Left))
	builder.WriteString(" block ")
	builder.WriteString(t.Name)
	builder.WriteString(" ")
	builder.WriteString(closeStmt(t.OpenTrim.Right))

	// Inline content: all children are text or short expressions (no nested
	// block/element). This is the common case for {% block %} wrapping JS or
	// CSS where embedded {{ x }} interpolations break naive block-format
	// rules (`\n\n` between children would add blank lines that compound on
	// every format pass). Concatenate children as-is so the embedded
	// whitespace from RawNodes drives layout.
	if blockHasInlineMixedContent(t.Children) {
		for _, child := range t.Children {
			// Twig comments inside inline-mixed bodies (e.g. {# note #}
			// between JS statements) get their visible indent from the
			// preceding RawNode; calling Dump(indent) would have them add
			// their own indent on top, compounding on every pass.
			if _, ok := child.(*TwigCommentNode); ok {
				builder.WriteString(child.Dump(0))
				continue
			}
			builder.WriteString(child.Dump(indent))
		}
		builder.WriteString(openStmt(t.CloseTrim.Left))
		builder.WriteString(" endblock ")
		builder.WriteString(closeStmt(t.CloseTrim.Right))
		return builder.String()
	}

	// Filter out empty nodes and normalize newlines
	var nonEmptyChildren NodeList
	for _, child := range t.Children {
		if raw, ok := child.(*RawNode); ok {
			if strings.TrimSpace(raw.Text) != "" {
				nonEmptyChildren = append(nonEmptyChildren, raw)
			}
		} else if twigBlock, ok := child.(*TwigBlockNode); ok {
			if strings.TrimSpace(twigBlock.Dump(0)) != "" {
				nonEmptyChildren = append(nonEmptyChildren, twigBlock)
			}
		} else {
			nonEmptyChildren = append(nonEmptyChildren, child)
		}
	}

	if len(nonEmptyChildren) > 0 {
		builder.WriteString("\n")
		childIndent := indent
		if indentConfig.TwigBlockIndentChildren {
			childIndent = indent + 1
		}

		for i, child := range nonEmptyChildren {
			if elementChild, ok := child.(*ElementNode); ok {
				builder.WriteString(elementChild.Dump(childIndent))
			} else if tplChild, ok := child.(*TemplateExpressionNode); ok {
				// Template expressions need proper indentation when they're direct children of twig blocks
				for j := 0; j < childIndent; j++ {
					builder.WriteString(indentStr)
				}
				builder.WriteString(tplChild.Dump(childIndent))
			} else if rawChild, ok := child.(*RawNode); ok {
				// Trim incidental whitespace from the source so re-formats
				// don't compound newlines on either side of the RawNode.
				for j := 0; j < childIndent; j++ {
					builder.WriteString(indentStr)
				}
				builder.WriteString(strings.TrimSpace(rawChild.Text))
			} else {
				builder.WriteString(child.Dump(childIndent))
			}

			_, isComment := child.(*CommentNode)

			if i < len(nonEmptyChildren)-1 {
				// Add an extra newline between elements
				if isComment {
					builder.WriteString("\n")
				} else {
					builder.WriteString("\n\n")
				}
			}
		}
		builder.WriteString("\n")

		for i := 0; i < indent; i++ {
			builder.WriteString(indentStr)
		}

		builder.WriteString(openStmt(t.CloseTrim.Left))
		builder.WriteString(" endblock ")
		builder.WriteString(closeStmt(t.CloseTrim.Right))
	} else {
		builder.WriteString(openStmt(t.CloseTrim.Left))
		builder.WriteString(" endblock ")
		builder.WriteString(closeStmt(t.CloseTrim.Right))
	}

	return builder.String()
}

func (t *TwigIfNode) Dump(indent int) string {
	var builder strings.Builder
	indentStr := indentConfig.GetIndent()
	writeIndent := func(n int) {
		for i := 0; i < n; i++ {
			builder.WriteString(indentStr)
		}
	}

	// Each branch (if + any elseifs) renders the same way: a header line
	// at `indent`, then its body indented one level deeper.
	for i, br := range t.Branches {
		writeIndent(indent)
		builder.WriteString(openStmt(br.Trim.Left))
		if i == 0 {
			builder.WriteString(" if ")
		} else {
			builder.WriteString(" elseif ")
		}
		builder.WriteString(br.Condition)
		builder.WriteString(" ")
		builder.WriteString(closeStmt(br.Trim.Right))
		writeIfBranchBody(&builder, br.Body, indent, indentStr)
	}

	if len(t.ElseChildren) > 0 {
		writeIndent(indent)
		builder.WriteString(openStmt(t.ElseTrim.Left))
		builder.WriteString(" else ")
		builder.WriteString(closeStmt(t.ElseTrim.Right))
		writeIfBranchBody(&builder, t.ElseChildren, indent, indentStr)
	}

	writeIndent(indent)
	builder.WriteString(openStmt(t.EndTrim.Left))
	builder.WriteString(" endif ")
	builder.WriteString(closeStmt(t.EndTrim.Right))
	return builder.String()
}

// writeIfBranchBody emits the body of a single if/elseif/else branch,
// filtering whitespace-only RawNodes and one-level-indented per child.
func writeIfBranchBody(builder *strings.Builder, children NodeList, indent int, indentStr string) {
	var nonEmpty NodeList
	for _, child := range children {
		if raw, ok := child.(*RawNode); ok {
			if strings.TrimSpace(raw.Text) == "" {
				continue
			}
			nonEmpty = append(nonEmpty, raw)
			continue
		}
		nonEmpty = append(nonEmpty, child)
	}
	if len(nonEmpty) == 0 {
		return
	}
	builder.WriteString("\n")
	for i, child := range nonEmpty {
		if elementChild, ok := child.(*ElementNode); ok {
			builder.WriteString(elementChild.Dump(indent + 1))
		} else {
			for j := 0; j < indent+1; j++ {
				builder.WriteString(indentStr)
			}
			builder.WriteString(strings.TrimSpace(child.Dump(indent + 1)))
		}
		if i < len(nonEmpty)-1 {
			builder.WriteString("\n")
		}
	}
	builder.WriteString("\n")
}

func (p *ParentNode) Dump(indent int) string {
	var builder strings.Builder
	indentStr := indentConfig.GetIndent()
	for i := 0; i < indent; i++ {
		builder.WriteString(indentStr)
	}
	builder.WriteString(openStmt(p.Trim.Left))
	builder.WriteString(" parent() ")
	builder.WriteString(closeStmt(p.Trim.Right))
	return builder.String()
}
