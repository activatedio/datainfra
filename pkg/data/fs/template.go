package fs

import (
	"bytes"
	"fmt"
	"io/fs"
	"path"
	"testing/fstest"
	"text/template"

	"github.com/activatedio/datainfra/pkg/symbols"
)

// TemplateOptions represents the configuration options for template processing.
type TemplateOptions struct {
	source  source
	symbols symbols.Symbols
	data    any
	funcs   func(symbols.Symbols) template.FuncMap
}

// TemplateOption defines a function type for configuring TemplateOptions during template processing.
type TemplateOption func(options *TemplateOptions)

// WithSource sets the source filesystem for template processing in TemplateOptions.
func WithSource(src fs.FS) TemplateOption {
	return func(options *TemplateOptions) {
		options.source = src.(source)
	}
}

// WithSymbolSource configures TemplateOptions to include a set of symbols for template processing.
func WithSymbolSource(symbols symbols.Symbols) TemplateOption {
	return func(options *TemplateOptions) {
		options.symbols = symbols
	}
}

// WithData sets the data for template processing in TemplateOptions.
func WithData(data any) TemplateOption {
	return func(options *TemplateOptions) {
		options.data = data
	}
}

// WithFuncs sets funcs to use for templating
func WithFuncs(funcs func(syms symbols.Symbols) template.FuncMap) TemplateOption {
	return func(options *TemplateOptions) {
		options.funcs = funcs
	}
}

type source interface {
	ReadDir(name string) ([]fs.DirEntry, error)
	ReadFile(name string) ([]byte, error)
}

// TemplateFS renders the source's template files, keeping their directory layout, and returns the result as a
// read-only filesystem. The rendered files are held in memory: nothing is written to disk, so there is nothing
// for the caller to clean up. Customize it with TemplateOptions for the source, symbols, functions and data.
func TemplateFS(opts ...TemplateOption) (fs.FS, error) {
	const rootDir = "."

	// Set up default options with a meaningful initial state
	o := &TemplateOptions{
		data: map[string]any{},
	}
	for _, applyOpt := range opts {
		applyOpt(o)
	}

	target := fstest.MapFS{}
	if err := processDir(rootDir, o, target); err != nil {
		return nil, fmt.Errorf("failed to process root directory '%s': %w", rootDir, err)
	}

	return target, nil
}

func processDir(dir string, o *TemplateOptions, target fstest.MapFS) error {

	entries, err := o.source.ReadDir(dir)
	if err != nil {
		return err
	}

	for _, e := range entries {
		name := path.Join(dir, e.Name())
		if e.IsDir() {
			// An entry of its own, so that an empty directory is kept.
			target[name] = &fstest.MapFile{Mode: fs.ModeDir | 0750}
			if err := processDir(name, o, target); err != nil {
				return err
			}
			continue
		}
		b, err := processTemplate(name, o)
		if err != nil {
			return err
		}
		target[name] = &fstest.MapFile{Data: b, Mode: 0640}
	}

	return nil
}

func processTemplate(name string, o *TemplateOptions) ([]byte, error) {

	b, err := o.source.ReadFile(name)
	if err != nil {
		return nil, err
	}

	t := template.New("file")
	if o.funcs != nil {
		t = t.Funcs(o.funcs(o.symbols))
	}
	t, err = t.Parse(string(b))
	if err != nil {
		return nil, err
	}

	var out bytes.Buffer
	if err := t.Execute(&out, o.data); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}
