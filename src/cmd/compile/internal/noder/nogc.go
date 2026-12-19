// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package noder

import (
	"cmd/compile/internal/base"
	"cmd/compile/internal/types2"
	"cmd/internal/objabi"
	"internal/buildcfg"
)

func standaloneLeaves() bool {
	return buildcfg.Experiment.NoGC && buildcfg.GOOS == "linux" && base.Debug.NoGCStrict == 2 &&
		(base.Ctxt.Pkgpath == "main" || !base.Flag.Std && objabi.NoGCModule(base.Ctxt.Pkgpath))
}

// Check resolved objects, including dot imports and aliased selectors,
// before inlining can hide a call or a read of an uninitialized global.
func checkNoGCUses(m posMap, pkg *types2.Package, info *types2.Info) {
	for id, obj := range info.Defs {
		if p, ok := obj.(*types2.PkgName); ok && id.Value == "_" {
			base.ErrorfAt(m.makeXPos(id.Pos()), 0, "nogcstrict: side-effect import %q requires initialization", p.Imported().Path())
		}
	}
	for id, obj := range info.Uses {
		if obj.Pkg() == nil || obj.Pkg() == pkg {
			continue
		}
		path := obj.Pkg().Path()
		if objabi.NoGCModule(path) {
			continue
		}
		name := path + "." + obj.Name()
		if objabi.NoGCImport(path) {
			switch x := obj.(type) {
			case *types2.TypeName:
				if name == "bytes.Buffer" || name == "strings.Builder" {
					continue
				}
			case *types2.Const:
				continue
			case *types2.Var:
				if objabi.NoGCMarker(name) {
					continue
				}
			case *types2.Func:
				if name == "strconv.Itoa" || name == "strconv.FormatInt" {
					continue
				}
				if recv := x.Signature().Recv(); recv != nil {
					if ptr, ok := recv.Type().(*types2.Pointer); ok {
						if t, ok := ptr.Elem().(*types2.Named); ok && (path == "bytes" && t.Obj().Name() == "Buffer" || path == "strings" && t.Obj().Name() == "Builder") {
							switch obj.Name() {
							case "Len", "Reset", "WriteString", "WriteByte", "Write", "String":
								continue
							}
						}
					}
					if t, ok := recv.Type().(*types2.Named); ok {
						name = path + "." + t.Obj().Name() + "." + obj.Name()
					} else {
						break
					}
				}
				if objabi.NoGCLeaf(name) {
					continue
				}
			}
		}
		base.ErrorfAt(m.makeXPos(id.Pos()), 0, "nogcstrict: unaudited standard library object %s", name)
	}
}
