package scheme

// maxBytecodeOptPasses bounds the iterative peephole / jump-threading / DCE loop.
const maxBytecodeOptPasses = 3

// optimizeVMChunk runs low-level, semantics-preserving bytecode optimizations
// over the chunk's main prototype and all nested lambda prototypes.
func optimizeVMChunk(chunk *VMChunk) {
	if chunk == nil || chunk.main == nil {
		return
	}
	optimizeVMProto(chunk.main)
}

// optimizeVMProto optimizes p.code in place and recurses into all nested protos.
func optimizeVMProto(p *VMProto) {
	if p == nil {
		return
	}
	for _, sub := range p.protos {
		optimizeVMProto(sub)
	}
	for pass := 0; pass < maxBytecodeOptPasses; pass++ {
		if !optimizeVMCodePass(p) {
			break
		}
	}
	p.maxStack = computeProtoMaxStack(p)
}

func computeProtoMaxStack(p *VMProto) int {
	if p == nil {
		return 32
	}
	n := len(p.code)
	minSafe := p.numLocals + 32
	if n == 0 {
		return minSafe
	}
	depths := make([]int, n)
	visited := make([]bool, n)
	depths[0] = p.numLocals
	visited[0] = true
	queue := []int{0}
	maxD := p.numLocals

	enqueue := func(pc, d int) {
		if pc < 0 || pc >= n {
			return
		}
		if d < 0 {
			d = 0
		}
		if !visited[pc] || d > depths[pc] {
			visited[pc] = true
			depths[pc] = d
			queue = append(queue, pc)
		}
	}

	for len(queue) > 0 {
		pc := queue[0]
		queue = queue[1:]
		d := depths[pc]
		if d > maxD {
			maxD = d
		}
		ins := p.code[pc]
		op := vmOp(ins & 0xFF)
		arg := int(ins >> 8)
		peak := d
		nextD := d
		fallthroughOK := true

		switch op {
		case opConst, opNil, opTrue, opFalse, opDup,
			opGetLocal, opGetLocalCell, opGetUpvalue, opGetFlatUpvalue,
			opGetGlobal, opClosure, opQuoteSyntax:
			nextD = d + 1
			peak = nextD
		case opPop, opSetLocal, opSetLocalCell, opSetUpvalue,
			opSetGlobal, opDefineGlobal, opJumpIfFalse:
			nextD = d - 1
		case opFastUnary:
			peak = d + 1
			nextD = d
		case opFastBinary:
			peak = d + 1
			nextD = d - 1
		case opSpreadCheck:
			nextD = d - 1 + arg
			if nextD > peak {
				peak = nextD
			}
		case opCall:
			nextD = d - arg
		case opTailCall, opReturn:
			fallthroughOK = false
		case opJump:
			fallthroughOK = false
			enqueue(pc+1+int(int32(ins)>>8), d)
		}

		if peak > maxD {
			maxD = peak
		}
		if op == opJumpIfFalse {
			enqueue(pc+1+int(int32(ins)>>8), nextD)
		}
		if fallthroughOK {
			enqueue(pc+1, nextD)
		}
	}

	need := maxD + 16
	if need < minSafe {
		return minSafe
	}
	return need
}

func isPurePushOp(op vmOp) bool {
	switch op {
	case opConst, opNil, opTrue, opFalse, opDup:
		return true
	}
	return false
}

func isJumpOp(op vmOp) bool {
	return op == opJump || op == opJumpIfFalse
}

// threadJumpTarget follows chains of unconditional opJump instructions while
// guarding against self-loops and multi-node cycles using tortoise/hare detection.
func threadJumpTarget(work []uint32, targets []int, start int) (int, bool) {
	n := len(work)
	cur := start
	slow := start
	for steps := 0; steps < n; steps++ {
		if cur < 0 || cur >= n || vmOp(work[cur]&0xff) != opJump {
			return cur, cur != start
		}
		next := targets[cur]
		if next == cur {
			return cur, cur != start
		}
		cur = next
		if steps&1 == 1 {
			if slow >= 0 && slow < n && vmOp(work[slow]&0xff) == opJump {
				slow = targets[slow]
			}
			if cur == slow {
				// Cycle of unconditional jumps; avoid churning the target.
				return start, false
			}
		}
	}
	return start, false
}

func optimizeVMCodePass(p *VMProto) bool {
	code := p.code
	n := len(code)
	if n == 0 {
		return false
	}

	work := make([]uint32, n)
	copy(work, code)
	targets := make([]int, n)
	removed := make([]bool, n)
	isTarget := make([]bool, n+1)

	for i, ins := range work {
		if isJumpOp(vmOp(ins & 0xff)) {
			targets[i] = i + 1 + int(int32(ins)>>8)
		}
	}

	changed := false

	// 1. Jump-to-jump threading.
	for i, ins := range work {
		if !isJumpOp(vmOp(ins & 0xff)) {
			continue
		}
		if newT, ok := threadJumpTarget(work, targets, targets[i]); ok {
			targets[i] = newT
			changed = true
		}
	}

	// Build jump target table from threaded targets before peephole/DCE.
	for i, ins := range work {
		if !isJumpOp(vmOp(ins & 0xff)) {
			continue
		}
		t := targets[i]
		if t >= 0 && t <= n {
			isTarget[t] = true
		}
	}

	// 2. Constant branch folding & 3. dead push/pop pair elimination.
	for i := 0; i+1 < n; i++ {
		if removed[i] || removed[i+1] || isTarget[i+1] {
			continue
		}
		op0 := vmOp(work[i] & 0xff)
		op1 := vmOp(work[i+1] & 0xff)

		if op0 == opTrue && op1 == opJumpIfFalse {
			removed[i] = true
			removed[i+1] = true
			changed = true
			i++
			continue
		}
		if op0 == opFalse && op1 == opJumpIfFalse {
			removed[i] = true
			work[i+1] = encodeSignedInst(opJump, 0) // target preserved in targets[i+1]
			changed = true
			continue
		}
		if isPurePushOp(op0) && op1 == opPop {
			removed[i] = true
			removed[i+1] = true
			changed = true
			i++
			continue
		}
	}

	// 4. Zero-offset jump elimination.
	for i := 0; i < n; i++ {
		if removed[i] {
			continue
		}
		if vmOp(work[i]&0xff) == opJump && targets[i] == i+1 {
			removed[i] = true
			changed = true
		}
	}

	// 5. Unreachable code elimination.
	unreachable := false
	for i := 0; i < n; i++ {
		if isTarget[i] {
			unreachable = false
		}
		if removed[i] {
			continue
		}
		if unreachable {
			removed[i] = true
			changed = true
			continue
		}
		op := vmOp(work[i] & 0xff)
		if op == opJump || op == opReturn || op == opTailCall {
			unreachable = true
		}
	}

	if !changed {
		return false
	}

	// Remap old instruction indices to new PCs.
	oldToNew := make([]int, n+1)
	newPC := 0
	for i := 0; i < n; i++ {
		oldToNew[i] = newPC
		if !removed[i] {
			newPC++
		}
	}
	oldToNew[n] = newPC

	out := make([]uint32, 0, newPC)
	for i := 0; i < n; i++ {
		if removed[i] {
			continue
		}
		ins := work[i]
		op := vmOp(ins & 0xff)
		if isJumpOp(op) {
			curPC := len(out)
			t := targets[i]
			var newTarget int
			if t < 0 {
				newTarget = 0
			} else if t > n {
				newTarget = newPC
			} else {
				newTarget = oldToNew[t]
			}
			ins = encodeSignedInst(op, newTarget-(curPC+1))
		}
		out = append(out, ins)
	}
	p.code = out
	return true
}
