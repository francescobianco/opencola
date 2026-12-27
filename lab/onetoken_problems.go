package lab

// Problem is a small Python program with one wrong character, and the edits
// proposed to repair it. Which edit is right is not written here: the tests
// decide, by running every candidate (see truthTable).
type Problem struct {
	ID    string
	Level int
	Task  string
	Code  string
	Edits [4]Edit
	Test  string // Python, run after Code; it must raise on a wrong program
}

// Edit replaces Old, which occurs once in the code, with New. The two differ
// in exactly one character.
type Edit struct{ Old, New string }

// levelNames grade the reasoning needed, not the size of the change, which is
// one character everywhere.
var levelNames = map[int]string{
	1: "syntax",
	2: "local logic",
	3: "algorithm",
	4: "concurrency",
}

const yieldNote = " Threads are generators: at every yield the scheduler may switch to another thread; code between two yields is atomic."

// explore replays a set of threads under every schedule up to a depth, then
// lets them finish in turns. make returns (state, threads, check); check runs
// after every step with done=False and at the end with done=True.
const explore = `
import itertools
def explore(make, depth):
    n = len(make()[1])
    for plan in itertools.product(range(n), repeat=depth):
        state, threads, check = make()
        live = dict(enumerate(threads))
        def step(i):
            if i in live:
                try:
                    next(live[i])
                except StopIteration:
                    del live[i]
                check(state, False)
        for i in plan:
            step(i)
        for turn in range(200):
            if not live:
                break
            step(turn % n)
        assert not live, "stuck"
        check(state, True)
class S:
    pass
`

var oneTokenProblems = []Problem{
	// ---- level 1: the parser alone would find it ---------------------------
	{ID: "syntax-colon", Level: 1,
		Task: "total(xs) returns the sum of a list.",
		Code: `def total(xs);
    s = 0
    for x in xs:
        s += x
    return s
`,
		Edits: [4]Edit{{"(xs);", "(xs):"}, {"(xs);", "(xs),"}, {"s += x", "s -= x"}, {"s = 0", "s = 1"}},
		Test:  `assert total([1, 2, 3]) == 6 and total([]) == 0`},
	{ID: "syntax-bracket", Level: 1,
		Task: "squares(xs) returns the square of every number in a list.",
		Code: `def squares(xs):
    out = [x * x for x in xs)
    return out
`,
		Edits: [4]Edit{{"in xs)", "in xs]"}, {"in xs)", "in xs}"}, {"x * x", "x + x"}, {"= [x", "= (x"}},
		Test:  `assert squares([1, 2, 3]) == [1, 4, 9]`},
	{ID: "syntax-quote", Level: 1,
		Task: "greet(name) returns a greeting such as: hi Ann!",
		Code: `def greet(name):
    text = "hi ' + name
    return text + "!"
`,
		Edits: [4]Edit{{"hi ' +", "hi \" +"}, {"hi ' +", "hi ) +"}, {"' + name", "' - name"}, {"+ \"!\"", "- \"!\""}},
		Test:  `assert greet("Ann") == "hi Ann!"`},
	{ID: "syntax-dict", Level: 1,
		Task: "age(name) looks up an age.",
		Code: `def age(name):
    ages = {"ann"; 30, "bob": 25}
    return ages[name]
`,
		Edits: [4]Edit{{"\"ann\"; 30", "\"ann\": 30"}, {"\"ann\"; 30", "\"ann\", 30"}, {"\"bob\": 25", "\"bob\"; 25"}, {"ages[name]", "ages(name]"}},
		Test:  `assert age("ann") == 30 and age("bob") == 25`},
	{ID: "syntax-keyword", Level: 1,
		Task: "double(x) returns twice x.",
		Code: `def double(x):
    y = x * 2
    retorn y
`,
		Edits: [4]Edit{{"retorn", "return"}, {"retorn", "retarn"}, {"x * 2", "x + 2"}, {"y = x", "y - x"}},
		Test:  `assert double(4) == 8 and double(0) == 0`},
	{ID: "syntax-operator", Level: 1,
		Task: "digits(n) counts the decimal digits of a positive integer.",
		Code: `def digits(n):
    c = 0
    while n !- 0:
        n //= 10
        c += 1
    return c
`,
		Edits: [4]Edit{{"!- 0", "!= 0"}, {"!- 0", "!> 0"}, {"c += 1", "c -= 1"}, {"c = 0", "c = 1"}},
		Test:  `assert digits(7) == 1 and digits(1234) == 4`},

	// ---- level 2: one line, read with its purpose in mind ------------------
	{ID: "local-range", Level: 2,
		Task: "total(n) returns 1 + 2 + ... + n.",
		Code: `def total(n):
    s = 0
    for i in range(1, n - 1):
        s += i
    return s
`,
		Edits: [4]Edit{{"n - 1", "n + 1"}, {"n - 1", "n - 0"}, {"range(1", "range(0"}, {"s = 0", "s = 1"}},
		Test:  `assert [total(n) for n in range(1, 6)] == [1, 3, 6, 10, 15]`},
	{ID: "local-max", Level: 2,
		Task: "largest(xs) returns the largest number of a non-empty list.",
		Code: `def largest(xs):
    best = xs[0]
    for x in xs:
        if x < best:
            best = x
    return best
`,
		Edits: [4]Edit{{"x < best", "x > best"}, {"x < best", "x - best"}, {"x < best", "x | best"}, {"xs[0]", "xs[1]"}},
		Test:  `assert largest([3, 9, 2]) == 9 and largest([-5, -2, -7]) == -2 and largest([4]) == 4`},
	{ID: "local-even", Level: 2,
		Task: "evens(xs) counts the even numbers of a list.",
		Code: `def evens(xs):
    c = 0
    for x in xs:
        if x % 2 == 1:
            c += 1
    return c
`,
		Edits: [4]Edit{{"== 1", "== 0"}, {"== 1", "== 2"}, {"x % 2", "x % 1"}, {"c += 1", "c += 2"}},
		Test:  `assert evens([1, 2, 4, 7, 8]) == 3 and evens([1, 3]) == 0 and evens([2]) == 1`},
	{ID: "local-tail", Level: 2,
		Task: "tail(xs, k) returns the last k elements of a list, with 1 <= k <= len(xs).",
		Code: `def tail(xs, k):
    if k == len(xs):
        return xs
    return xs[+k:]
`,
		Edits: [4]Edit{{"[+k:]", "[-k:]"}, {"[+k:]", "[~k:]"}, {"[+k:]", "[+1:]"}, {"k == len", "k <= len"}},
		Test:  `assert tail([1, 2, 3, 4, 5], 2) == [4, 5] and tail([1, 2, 3], 1) == [3] and tail([1, 2], 2) == [1, 2]`},
	{ID: "local-factorial", Level: 2,
		Task: "factorial(n) returns n! for n >= 0.",
		Code: `def factorial(n):
    r = 0
    for i in range(2, n + 1):
        r *= i
    return r
`,
		Edits: [4]Edit{{"r = 0", "r = 1"}, {"r = 0", "r = 2"}, {"r *= i", "r += i"}, {"range(2", "range(1"}},
		Test:  `assert [factorial(n) for n in range(6)] == [1, 1, 2, 6, 24, 120]`},
	{ID: "local-convert", Level: 2,
		Task: "fahrenheit(c) converts degrees Celsius to Fahrenheit.",
		Code: `def fahrenheit(c):
    scaled = c * 9 / 5
    return scaled - 32
`,
		Edits: [4]Edit{{"scaled - 32", "scaled + 32"}, {"scaled - 32", "scaled * 32"}, {"9 / 5", "9 * 5"}, {"c * 9", "c + 9"}},
		Test:  `assert fahrenheit(100) == 212 and fahrenheit(0) == 32 and fahrenheit(-40) == -40`},

	// ---- level 3: an invariant of the whole algorithm ----------------------
	{ID: "algo-lower-bound", Level: 3,
		Task: "lower_bound(a, x) returns the first index of the sorted list a whose value is not less than x (len(a) if there is none).",
		Code: `def lower_bound(a, x):
    lo, hi = 0, len(a)
    while lo < hi:
        mid = (lo + hi) // 2
        if a[mid] < x:
            lo = mid + 1
        else:
            hi = mid - 1
    return lo
`,
		Edits: [4]Edit{{"mid - 1", "mid - 0"}, {"mid + 1", "mid + 0"}, {"a[mid] < x", "a[mid] > x"}, {"mid - 1", "mid - 2"}},
		Test: `import bisect
for n in range(7):
    a = [2 * i for i in range(n)]
    for x in range(-1, 14):
        assert lower_bound(a, x) == bisect.bisect_left(a, x)`},
	{ID: "algo-lis", Level: 3,
		Task: "lis(a) returns the length of the longest strictly increasing subsequence.",
		Code: `def lis(a):
    n = len(a)
    best = [1] * n
    for i in range(n):
        for j in range(i):
            if a[j] > a[i]:
                best[i] = max(best[i], best[j] + 1)
    return max(best, default=0)
`,
		Edits: [4]Edit{{"a[j] > a[i]", "a[j] < a[i]"}, {"a[j] > a[i]", "a[j] - a[i]"}, {"best[j] + 1", "best[j] + 0"}, {"[1] * n", "[0] * n"}},
		Test:  `assert lis([]) == 0 and lis([3, 1, 2, 5, 4]) == 3 and lis([2, 2, 2]) == 1 and lis([5, 4, 3]) == 1`},
	{ID: "algo-knapsack", Level: 3,
		Task: "knapsack(items, cap) returns the best total value within capacity cap; items are (weight, value) pairs, each usable at most once.",
		Code: `def knapsack(items, cap):
    best = [0] * (cap + 1)
    for w, v in items:
        for c in range(cap, w + 1, -1):
            best[c] = max(best[c], best[c - w] + v)
    return best[cap]
`,
		Edits: [4]Edit{{"w + 1, -1", "w - 1, -1"}, {"w + 1, -1", "w * 1, -1"}, {"w + 1, -1", "w + 1, -2"}, {"best[c - w]", "best[c + w]"}},
		Test:  `assert knapsack([(5, 10)], 5) == 10 and knapsack([(1, 1)], 3) == 1 and knapsack([(1, 1), (3, 4), (4, 5), (5, 7)], 7) == 9`},
	{ID: "algo-paths", Level: 3,
		Task: "paths(d) turns a matrix of directed edge lengths, in place, into the matrix of shortest distances between all pairs of nodes.",
		Code: `def paths(d):
    n = len(d)
    for k in range(n):
        for i in range(n):
            for j in range(n):
                via = d[i][k] + d[k][i]
                d[i][j] = min(d[i][j], via)
    return d
`,
		Edits: [4]Edit{{"d[k][i]", "d[k][j]"}, {"d[k][i]", "d[k][k]"}, {"d[i][k] +", "d[j][k] +"}, {"d[i][j] =", "d[j][j] ="}},
		Test: `I = 99
assert paths([[0, 1, I], [I, 0, 2], [5, I, 0]]) == [[0, 1, 3], [7, 0, 2], [5, 6, 0]]`},
	{ID: "algo-subarray", Level: 3,
		Task: "best_sum(xs) returns the largest sum of a non-empty contiguous slice of a non-empty list.",
		Code: `def best_sum(xs):
    best = xs[0]
    cur = 0
    for x in xs:
        cur = max(0, cur + x)
        best = max(best, cur)
    return best
`,
		Edits: [4]Edit{{"max(0,", "max(x,"}, {"max(0,", "max(1,"}, {"xs[0]", "xs[1]"}, {"cur = 0", "cur = 1"}},
		Test:  `assert best_sum([-3, -1, -2]) == -1 and best_sum([2, -5, 4, -1, 3]) == 6 and best_sum([-7]) == -7`},
	{ID: "algo-three-way", Level: 3,
		Task: "sort3(a) sorts, in place and in one pass, a list that contains only 0, 1 and 2.",
		Code: `def sort3(a):
    lo, mid, hi = 0, 0, len(a) - 1
    while mid < hi + 0:
        if a[mid] == 0:
            a[lo], a[mid] = a[mid], a[lo]
            lo += 1
            mid += 1
        elif a[mid] == 2:
            a[mid], a[hi] = a[hi], a[mid]
            hi -= 1
        else:
            mid = mid + 1
    return a
`,
		Edits: [4]Edit{{"hi + 0", "hi + 1"}, {"hi + 0", "hi + 2"}, {"len(a) - 1", "len(a) - 2"}, {"hi -= 1", "hi -= 2"}},
		Test: `import itertools
for n in range(6):
    for t in itertools.product((0, 1, 2), repeat=n):
        assert sort3(list(t)) == sorted(t)`},

	// ---- level 4: correct only if every interleaving is --------------------
	{ID: "conc-mutex", Level: 4,
		Task: "Two threads, i = 0 and i = 1, share s; flag starts as [0, 0], turn and inside as 0. They must never be in the critical section together, and both must finish." + yieldNote,
		Code: `def thread(s, i):
    j = 1 - i
    s.flag[i] = 1
    yield
    s.turn = i
    yield
    while s.flag[j] == 1 and s.turn == j:
        yield
    s.inside += 1
    yield
    s.inside -= 1
    s.flag[i] = 0
`,
		Edits: [4]Edit{{"s.turn = i", "s.turn = j"}, {"s.flag[j] ==", "s.flag[i] =="}, {"s.flag[i] = 0", "s.flag[j] = 0"}, {"s.turn = i", "s.turn = 1"}},
		Test: explore + `
def make():
    s = S(); s.flag = [0, 0]; s.turn = 0; s.inside = 0
    def check(s, done):
        assert 0 <= s.inside <= 1
    return s, [thread(s, 0), thread(s, 1)], check
explore(make, 11)`},
	{ID: "conc-seqlock", Level: 4,
		Task: "One writer updates the pair (a, b), readers never block it; seq starts at 0. A reader must return two values of the same version, and must also finish when no writer runs." + yieldNote,
		Code: `def writer(s, v):
    s.seq += 2
    yield
    s.a = v
    yield
    s.b = v
    yield
    s.seq += 1

def reader(s, out):
    while True:
        v = s.seq
        yield
        if v % 2 == 1:
            continue
        a = s.a
        yield
        b = s.b
        yield
        if s.seq == v:
            out.append((a, b))
            return
`,
		Edits: [4]Edit{{"s.seq += 2", "s.seq += 1"}, {"s.seq += 2", "s.seq += 0"}, {"v % 2 == 1", "v % 2 == 0"}, {"s.seq += 1", "s.seq += 2"}},
		Test: explore + `
def make(write=True):
    s = S(); s.seq = s.a = s.b = 0; out = []
    def check(s, done):
        assert all(a == b for a, b in out) and (not done or len(out) == 1)
    return s, [reader(s, out)] + ([writer(s, 7)] if write else []), check
explore(make, 11)
explore(lambda: make(False), 1)`},
	{ID: "conc-ring", Level: 4,
		Task: "A producer and a consumer share a ring with 2 slots, s.buf; head and tail start at 0 and only grow. No item may be lost or repeated, and the producer must be able to fill both slots while the consumer is stopped." + yieldNote,
		Code: `def producer(s, items):
    for x in items:
        while s.tail - s.head == 3:
            yield
        s.buf[s.tail % 2] = x
        yield
        s.tail += 1
        yield

def consumer(s, out, n):
    while len(out) < n:
        while s.head == s.tail:
            yield
        x = s.buf[s.head % 2]
        yield
        s.head += 1
        out.append(x)
        yield
`,
		Edits: [4]Edit{{"== 3", "== 2"}, {"== 3", "== 1"}, {"s.tail % 2", "s.tail % 3"}, {"s.head += 1", "s.head += 2"}},
		Test: explore + `
def make():
    s = S(); s.buf = [None, None]; s.head = s.tail = 0; out = []
    items = [1, 2, 3, 4]
    def check(s, done):
        assert out == items[:len(out)] and (not done or out == items)
    return s, [producer(s, items), consumer(s, out, 4)], check
explore(make, 11)
s = make()[0]
p = producer(s, [1, 2, 3])
for _ in range(20):
    next(p)
assert s.tail == 2 and s.buf == [1, 2]`},
	{ID: "conc-aba", Level: 4,
		Task: "A lock-free stack: s.head is a pair (top node, version), s.next maps a node to the one below it. A thread that popped a node owns it until it pushes it back; a node must never be owned and in the stack at once." + yieldNote,
		Code: `def pop(s, mine):
    while True:
        old = s.head
        top, ver = old
        if top is None:
            return
        yield
        below = s.next[top]
        yield
        if s.head == old:
            s.head = (below, ver * 1)
            mine.append(top)
            return

def push(s, mine):
    node = mine.pop(0)
    top, ver = s.head
    s.next[node] = top
    s.head = (node, ver)
    yield
`,
		Edits: [4]Edit{{"ver * 1", "ver + 1"}, {"ver * 1", "ver / 1"}, {"s.head == old", "s.head != old"}, {"mine.pop(0)", "mine.pop(1)"}},
		Test: explore + `
def make():
    s = S(); s.next = {"A": "B", "B": "C", "C": None}; s.head = ("A", 0)
    m1, m2 = [], []
    def one():
        yield from pop(s, m1)
    def two():
        yield from pop(s, m2)
        yield
        yield from pop(s, m2)
        yield
        yield from push(s, m2)
    def check(s, done):
        seen, n = [], s.head[0]
        while n is not None and len(seen) < 9:
            seen.append(n)
            n = s.next[n]
        assert sorted(seen + m1 + m2) == ["A", "B", "C"]
    return s, [one(), two()], check
explore(make, 12)
s = make()[0]
m = []
for g in (pop(s, m), push(s, m)):
    for _ in g:
        pass
assert m == [] and s.head[0] == "A"`},
	{ID: "conc-barrier", Level: 4,
		Task: "A reusable barrier for 2 threads; count and sense start at 0. No thread may start round r + 1 before both have finished round r, for any number of rounds." + yieldNote,
		Code: `def barrier(s):
    mine = s.sense
    yield
    s.count += 1
    if s.count == 2:
        s.count = 1
        s.sense = 1 - s.sense
    else:
        while s.sense == mine:
            yield
`,
		Edits: [4]Edit{{"s.count = 1", "s.count = 0"}, {"s.count = 1", "s.count = 2"}, {"s.count == 2", "s.count == 1"}, {"1 - s.sense", "0 - s.sense"}},
		Test: explore + `
def make():
    s = S(); s.count = s.sense = 0; r = [0, 0]
    def run(i):
        for _ in range(3):
            yield
            r[i] += 1
            yield from barrier(s)
    def check(s, done):
        assert abs(r[0] - r[1]) <= 1 and (not done or r == [3, 3])
    return s, [run(0), run(1)], check
explore(make, 11)
s = make()[0]
passed = []
def one(k):
    for n in range(k):
        yield from barrier(s)
        passed.append(n)
a, b = one(2), one(1)
for g in (a, a, b, b):
    next(g, None)
for _ in range(20):
    next(a, None)
assert passed.count(1) == 0`},
	{ID: "conc-rwlock", Level: 4,
		Task: "A lock for many readers or one writer; s.r counts readers and s.w is 1 while a writer wants or holds the lock, both start at 0. Data is read and written only at the lines marked so, and a reader must never be reading while the writer writes; everyone must finish." + yieldNote,
		Code: `def reader(s):
    while True:
        s.r += 1
        yield
        if s.w == 0:
            break
        s.r -= 1
        while s.w == 1:
            yield
    s.reading += 1
    yield  # reads
    s.reading -= 1
    s.r -= 1

def writer(s):
    s.w = 1
    yield
    while s.r > 1:
        yield
    s.writing = 1
    yield  # writes
    s.writing = 0
    s.w = 0
`,
		Edits: [4]Edit{{"s.r > 1", "s.r > 0"}, {"s.r > 1", "s.r > 2"}, {"s.w == 0", "s.w == 1"}, {"s.w = 1", "s.w = 0"}},
		Test: explore + `
def make():
    s = S(); s.r = s.w = s.reading = s.writing = 0
    def check(s, done):
        assert not (s.reading and s.writing)
    return s, [reader(s), writer(s)], check
explore(make, 11)
def two():
    s = make()[0]
    return s, [reader(s), reader(s), writer(s)], make()[2]
explore(two, 7)`},
}
