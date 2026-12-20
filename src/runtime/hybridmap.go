// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package runtime

import (
	"internal/abi"
	"internal/goexperiment"
	"internal/runtime/maps"
)

// Direct-mapped and bounded independently of the number of types in
// the program. A collision can only evict an idle map. In ordinary
// builds this array has zero length.
type hybridMapCache [4 * goexperiment.HybridGCInt]struct {
	typ *abi.MapType
	m   *maps.Map
}
