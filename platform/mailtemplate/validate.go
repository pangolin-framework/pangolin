package mailtemplate

import (
	"fmt"
	htmltpl "html/template"
	"strings"
	texttpl "text/template"
	"text/template/parse"
	"time"
)

func staticSafeTextFuncs() texttpl.FuncMap {
	return texttpl.FuncMap{
		"L":          func(string, ...any) string { return "" },
		"LT":         func(string, string, ...any) string { return "" },
		"FormatTime": func(time.Time, string) string { return "" },
		"upper":      strings.ToUpper,
		"lower":      strings.ToLower,
		"trim":       strings.TrimSpace,
		"default":    defaultValue,
	}
}

func staticSafeHTMLFuncs() htmltpl.FuncMap {
	return htmltpl.FuncMap{
		"L":          func(string, ...any) string { return "" },
		"LT":         func(string, string, ...any) string { return "" },
		"FormatTime": func(time.Time, string) string { return "" },
		"upper":      strings.ToUpper,
		"lower":      strings.ToLower,
		"trim":       strings.TrimSpace,
		"default":    defaultValue,
	}
}

func defaultValue(fallback, val any) any {
	if val == nil {
		return fallback
	}
	if s, ok := val.(string); ok && strings.TrimSpace(s) == "" {
		return fallback
	}
	return val
}

func checkSourceSize(field, src string, maxBytes int64) error {
	if maxBytes <= 0 {
		maxBytes = DefaultMaxTemplateBytes
	}
	if int64(len(src)) > maxBytes {
		return fmt.Errorf("%w: %s exceeds %d bytes", ErrTemplateTooLarge, field, maxBytes)
	}
	return nil
}

func checkSafeTree(field string, tree *parse.Tree) error {
	if tree == nil || tree.Root == nil {
		return nil
	}
	var walk func(parse.Node) error
	walk = func(n parse.Node) error {
		if n == nil {
			return nil
		}
		switch node := n.(type) {
		case *parse.ListNode:
			if node == nil {
				return nil
			}
			for _, child := range node.Nodes {
				if err := walk(child); err != nil {
					return err
				}
			}
		case *parse.TemplateNode:
			return fmt.Errorf("%w: %s forbids {{template %q}} directive", ErrUnsafeTemplate, field, node.Name)
		case *parse.IfNode:
			if err := walk(node.List); err != nil {
				return err
			}
			return walk(node.ElseList)
		case *parse.RangeNode:
			if err := walk(node.List); err != nil {
				return err
			}
			return walk(node.ElseList)
		case *parse.WithNode:
			if err := walk(node.List); err != nil {
				return err
			}
			return walk(node.ElseList)
		}
		return nil
	}
	return walk(tree.Root)
}

// ValidateTemplateSource validates Subject, HTML, and Text template source for
// size caps, parse syntax, and forbidden define/block/template directives.
func ValidateTemplateSource(subject, htmlBody, textBody string, maxTemplateBytes int64) error {
	if strings.TrimSpace(subject) == "" {
		return fmt.Errorf("%w: subject template required", ErrInvalid)
	}
	if strings.TrimSpace(htmlBody) == "" && strings.TrimSpace(textBody) == "" {
		return fmt.Errorf("%w: html or text template body required", ErrInvalid)
	}
	if err := checkSourceSize("subject", subject, maxTemplateBytes); err != nil {
		return err
	}
	if err := checkSourceSize("html_body", htmlBody, maxTemplateBytes); err != nil {
		return err
	}
	if err := checkSourceSize("text_body", textBody, maxTemplateBytes); err != nil {
		return err
	}

	subTpl, err := texttpl.New("subject").Funcs(staticSafeTextFuncs()).Parse(subject)
	if err != nil {
		return fmt.Errorf("%w: subject: %w", ErrCompileFailed, err)
	}
	if len(subTpl.Templates()) != 1 {
		return fmt.Errorf("%w: subject forbids {{define}}/{{block}} declarations", ErrUnsafeTemplate)
	}
	if err := checkSafeTree("subject", subTpl.Tree); err != nil {
		return err
	}

	if htmlBody != "" {
		hTpl, err := htmltpl.New("html").Funcs(staticSafeHTMLFuncs()).Parse(htmlBody)
		if err != nil {
			return fmt.Errorf("%w: html_body: %w", ErrCompileFailed, err)
		}
		if len(hTpl.Templates()) != 1 {
			return fmt.Errorf("%w: html_body forbids {{define}}/{{block}} declarations", ErrUnsafeTemplate)
		}
		if err := checkSafeTree("html_body", hTpl.Tree); err != nil {
			return err
		}
	}

	if textBody != "" {
		tTpl, err := texttpl.New("text").Funcs(staticSafeTextFuncs()).Parse(textBody)
		if err != nil {
			return fmt.Errorf("%w: text_body: %w", ErrCompileFailed, err)
		}
		if len(tTpl.Templates()) != 1 {
			return fmt.Errorf("%w: text_body forbids {{define}}/{{block}} declarations", ErrUnsafeTemplate)
		}
		if err := checkSafeTree("text_body", tTpl.Tree); err != nil {
			return err
		}
	}
	return nil
}

// ValidateLayoutSource validates HTML and Text layout template source for size
// caps, parse syntax, and forbidden define/block/template directives.
func ValidateLayoutSource(htmlBody, textBody string, maxTemplateBytes int64) error {
	if strings.TrimSpace(htmlBody) == "" && strings.TrimSpace(textBody) == "" {
		return fmt.Errorf("%w: html or text layout body required", ErrInvalid)
	}
	if err := checkSourceSize("layout_html", htmlBody, maxTemplateBytes); err != nil {
		return err
	}
	if err := checkSourceSize("layout_text", textBody, maxTemplateBytes); err != nil {
		return err
	}
	if htmlBody != "" {
		hTpl, err := htmltpl.New("layout_html").Funcs(staticSafeHTMLFuncs()).Parse(htmlBody)
		if err != nil {
			return fmt.Errorf("%w: layout_html: %w", ErrCompileFailed, err)
		}
		if len(hTpl.Templates()) != 1 {
			return fmt.Errorf("%w: layout_html forbids {{define}}/{{block}} declarations", ErrUnsafeTemplate)
		}
		if err := checkSafeTree("layout_html", hTpl.Tree); err != nil {
			return err
		}
	}
	if textBody != "" {
		tTpl, err := texttpl.New("layout_text").Funcs(staticSafeTextFuncs()).Parse(textBody)
		if err != nil {
			return fmt.Errorf("%w: layout_text: %w", ErrCompileFailed, err)
		}
		if len(tTpl.Templates()) != 1 {
			return fmt.Errorf("%w: layout_text forbids {{define}}/{{block}} declarations", ErrUnsafeTemplate)
		}
		if err := checkSafeTree("layout_text", tTpl.Tree); err != nil {
			return err
		}
	}
	return nil
}
