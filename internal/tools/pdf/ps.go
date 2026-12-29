// Copyright 2014 The Go Authors.  All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.
//
// Forked and hardened from github.com/dslipak/pdf (derived from rsc.io/pdf).

package pdf

import (
	"context"
	"io"
)

type stack struct {
	items []Value
}

func (stk *stack) len() int {
	return len(stk.items)
}

func (stk *stack) push(v Value) {
	if len(stk.items) >= maxStackSize {
		abortf("malformed PDF: interpreter stack overflow")
	}
	stk.items = append(stk.items, v)
}

func (stk *stack) pop() Value {
	n := len(stk.items)
	if n == 0 {
		return Value{}
	}
	v := stk.items[n-1]
	stk.items[n-1] = Value{}
	stk.items = stk.items[:n-1]
	return v
}

func newDictValue() Value {
	return Value{data: make(dict)}
}

// interpret interprets a PDF content or CMap stream as a restricted PostScript
// program with bounded operations, stack size, dict depth, and ctx checks.
func interpret(ctx context.Context, strm Value, do func(stk *stack, op string)) {
	rd := strm.reader()
	defer func() { _ = rd.Close() }()
	b := newBuffer(ctx, rd, 0)
	b.allowEOF = true
	b.allowObjptr = false
	b.allowStream = false
	var stk stack
	var dicts []dict

	for ops := 0; ops < maxInterpretOps; ops++ {
		tok := b.readToken()
		if tok == io.EOF {
			return
		}
		if kw, ok := tok.(keyword); ok {
			handled, nextDicts := handleBuiltinPSOp(kw, &stk, dicts)
			dicts = nextDicts
			if handled {
				continue
			}
			if kw != "null" && kw != "[" && kw != "]" && kw != "<<" && kw != ">>" {
				if !pushFromDicts(kw, &stk, dicts) {
					do(&stk, string(kw))
				}
				continue
			}
		}
		b.unreadToken(tok)
		obj, err := b.readObject()
		if err != nil {
			return
		}
		stk.push(Value{data: obj})
	}
	abortf("malformed PDF: stream exceeds interpreter op limit")
}

func pushFromDicts(kw keyword, stk *stack, dicts []dict) bool {
	for i := len(dicts) - 1; i >= 0; i-- {
		if v, ok := dicts[i][name(kw)]; ok {
			stk.push(Value{data: v})
			return true
		}
	}
	return false
}

// handleBuiltinPSOp runs the dictionary operators. One whose operands do not
// fit is skipped rather than aborting: a font's character map can use
// PostScript this interpreter does not know, and an abort here would lose the
// whole document over a dictionary no text depends on. Safety limits still
// abort.
func handleBuiltinPSOp(kw keyword, stk *stack, dicts []dict) (bool, []dict) {
	switch kw {
	case "dict":
		stk.pop()
		stk.push(newDictValue())
	case "currentdict":
		if len(dicts) == 0 {
			stk.push(newDictValue())
			break
		}
		stk.push(Value{data: dicts[len(dicts)-1]})
	case "begin":
		d, ok := stk.pop().data.(dict)
		if !ok {
			// Open an empty one, so the matching end closes it and not an
			// outer dictionary.
			d = make(dict)
		}
		if len(dicts) >= maxDictDepth {
			abortf("dict stack overflow")
		}
		dicts = append(dicts, d)
	case "end":
		if len(dicts) > 0 {
			dicts = dicts[:len(dicts)-1]
		}
	case "def":
		val := stk.pop()
		key, ok := stk.pop().data.(name)
		if ok && len(dicts) > 0 {
			dicts[len(dicts)-1][key] = val.data
		}
	case "pop":
		stk.pop()
	default:
		return false, dicts
	}
	return true, dicts
}
