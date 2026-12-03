# CAL — Collatz Artificial Life

[Українська](#українська) · [English](#english)

## Українська

Замкнене цифрове середовище, у якому популяція програм-організмів еволюційно шукає алгоритмічні способи дослідження гіпотези Коллатца: рекорди траєкторій, гіпотези, контрприклади та кандидатні докази для незалежної перевірки.

### Стан

Реалізовано фазу 0: математичне ядро та журнал відкриттів. Фаза 1 (перший живий світ) у роботі: готові віртуальна машина організмів і геноми з мутаціями; оцінювач, екосистема й веб-спостерігач ще не реалізовані. Концепція, математичні визначення та архітектурні вимоги описані в [HANDOFF.md](HANDOFF.md), план робіт — у [TODO.md](TODO.md).

### Вимоги

- Go 1.27 або новіший.

### Тести

```bash
go test ./...
```

### Пакет `collatz`

Точне ядро Коллатца на `math/big` без межі розрядності. Функції не змінюють аргументи; недопустимі аргументи повертають помилку (`ErrNonPositive`, `ErrNotOdd`, `ErrNotBlockStart`, `ErrUnknownMap`). Усі ітеративні функції приймають бюджет кроків.

| Функція | Що повертає |
|---|---|
| `C(n)` | Стандартний крок: `n/2` для парного, `3n+1` для непарного `n ≥ 1` |
| `T(n)` | Прискорений крок `(3n+1)/2^v₂(3n+1)` для непарного `n ≥ 1` |
| `V2(m)` | `v₂(m)` — показник найбільшого степеня 2, що ділить `m ≥ 1` |
| `R(n)` | `r(n) = v₂(n+1)` для непарного `n` — кількість кінцевих одиниць у двійковому записі |
| `Analyze(n, map, budget)` | Метрики траєкторії для `Standard` або `Accelerated` |
| `DetectCycle(n, map, budget)` | Точне виявлення циклу (алгоритм Брента): індекс входу, довжина, мінімальний елемент, ознака тривіального циклу |
| `Block(y)` | Перехід між станами `r = 1`: `a`, `z`, `q`, `u`, `w = 2·3^(q−1)·u − 1`, кількість кроків `T` |

Відповідність метрикам HANDOFF.md (розд. 10):

| Метрика | Поле |
|---|---|
| `total_stopping_time` | `Analyze(n, Standard, …).StoppingTime` |
| `odd_stopping_time` | `Analyze(n, Accelerated, …).StoppingTime` |
| `first_descent_time` | `Analyze(n, Standard, …).FirstDescentTime` |
| `odd_first_descent_time` | `Analyze(n, Accelerated, …).FirstDescentTime` |
| `peak_value`, `peak_time` | `PeakValue`, `PeakTime` (перше досягнення піку) |
| `peak_ratio` | `PeakRatio()` — точний дріб `big.Rat` |
| `trajectory_length` | `Steps` — кількість обчислених кроків (станів на 1 більше) |
| `macrocycle_length` | `Block(y).Steps` — кількість кроків `T` від `y` до `w` (дорівнює `q`) |
| `cycle_candidate` | `DetectCycle(…)`: `Found` і `Trivial = false` |

Поля `StoppingTime` і `FirstDescentTime` мають значення лише разом з ознаками `Reached1` і `Descended`; інакше подія не відбулася в межах бюджету.

### Пакет `ledger`

Журнал відкриттів, у який записи лише додаються (HANDOFF.md, розд. 9, 10): один JSON-об'єкт на рядок (JSON Lines).

| Функція | Що робить |
|---|---|
| `NewWriter(w, last)` | Створює запис у потік; `last` — останній наявний запис для продовження або `nil` для нового журналу |
| `Writer.Append(r)` | Перевіряє запис, заповнює `schema`, `seq`, `prev_hash`, `hash`, записує рядок. Після помилки запису наступні виклики повертають `ErrWriterFailed` |
| `ReadAll(r)` | Читає журнал і перевіряє кожен рядок; повертає записи до першої помилки з номером рядка |
| `Reproduce(r)` | Заново обчислює значення запису через пакет `collatz` і порівнює із записаним |

Поля запису: `schema`, `seq`, `prev_hash`, `recorded_at` (UTC), `start`, `map` (`standard` / `accelerated`), `metric` (метрики розд. 10, крім `compute_cost` і `novelty_score`), `value`, `budget`, `status` (`empirical` / `candidate` / `counterexample` / `formally_proven`), `compute_cost`, `organism` (ідентифікатор, hash і версія геному, покоління, батьки, seed), `verifications`, `hash`.

- `start` і `value` — десяткові рядки без знака й провідних нулів; `peak_ratio` — нескоротний дріб `p/q`; для `cycle_candidate` значення — довжина циклу.
- `hash` — SHA-256 байтів рядка з порожнім полем `hash`; поле `hash` завжди останнє. Будь-яка зміна байтів рядка, видалення чи перестановка рядків усередині журналу та обрізаний останній рядок виявляються під час читання.
- Обмеження: видалення останніх рядків цілком або переписування рядка разом з усіма наступними не виявляються без зовнішнього якоря — останніх `seq` і `hash`, збережених поза файлом журналу.
- Статус `counterexample` дозволений лише для `cycle_candidate`.

### Пакет `vm`

Віртуальна машина, що виконує геноми організмів: лінійний регістровий байткод над великими числами. Повний опис інструкцій, вартості й лімітів — [docs/vm.md](docs/vm.md).

- `Run(prog, limits, costs, state, rng)` виконує програму один раз і повертає причину зупинки, кроки, витрачене паливо, подані числа (`SUBMIT`) і регістри.
- 16 регістрів `big.Int`, постійна пам'ять організму між запусками (`State`), `r0` на старті — вік організму.
- Будь-яка послідовність інструкцій — коректна програма; ціна інструкції росте з розміром операндів; ліміти: паливо, кроки, розмір значення в бітах, кількість `SUBMIT`.
- Пакет не має доступу до файлів, мережі, журналу чи оцінювача.

### Пакет `genome`

Геноми організмів — програми для `vm` (HANDOFF.md, розд. 5, 6.1).

| Функція | Що робить |
|---|---|
| `Random(cfg, rng)` | Випадковий канонічний геном довжиною від `MinLen` до `InitMaxLen` |
| `Mutate(parent, cfg, rng)` | Нащадок-копія з мутаціями та їхній список (вид, позиція, довжина); батько не змінюється |
| `Encode()` / `Decode(data)` | Двійковий формат: байт версії, далі 12 байтів на інструкцію |
| `Hash()` | SHA-256 закодованого геному |
| `String()` | Дизасемблер, одна інструкція на рядок |
| `Validate(cfg)`, `Config.Validate()` | Перевірка канонічності геному й узгодженості конфігурації |

Види мутацій: `point` (опкод), `operand` (регістр), `constant` (крок ±1..8 або нове значення), `insert`, `delete`, `duplicate` (фрагмент до `MaxDupLen`). Вид обирається пропорційно вагам серед застосовних (на `MaxLen` немає вставки й дублювання, на `MinLen` — видалення). Перша мутація обов'язкова, кожна наступна — з імовірністю `ContinueProb`, не більше `MaxMutations`. Значення за замовчуванням — `DefaultConfig`.

### Структура

| Шлях | Призначення |
|---|---|
| `collatz/` | Математичне ядро: функції, метрики, детектор циклів, блоковий перехід, тести |
| `ledger/` | Журнал відкриттів: формат запису, запис і читання з перевіркою, відтворення, тести |
| `vm/` | Віртуальна машина організмів, тести й fuzz-тест |
| `genome/` | Геноми: генерація, мутації, hash, серіалізація, тести |
| `docs/vm.md` | Інструкції, вартість і ліміти VM |
| `HANDOFF.md` | Концепція, математичні визначення, архітектура та план фаз |
| `TODO.md` | Пункти роботи та їхня історія |
| `go.mod` | Go-модуль `github.com/andysu/colatz-game` |

## English

A closed digital environment in which a population of program organisms evolves algorithmic ways to study the Collatz conjecture: trajectory records, conjectures, counterexamples and candidate proofs for independent verification.

### Status

Phase 0 is implemented: the mathematical core and the discovery ledger. Phase 1 (the first living world) is in progress: the organism virtual machine and genomes with mutations are done; the evaluator, the ecosystem and the web observer are not implemented yet. The concept, mathematical definitions and architecture requirements are in [HANDOFF.md](HANDOFF.md) (Ukrainian); the work plan is in [TODO.md](TODO.md) (Ukrainian).

### Requirements

- Go 1.27 or newer.

### Tests

```bash
go test ./...
```

### Package `collatz`

Exact Collatz core on `math/big` with no bit-width limit. Functions never modify their arguments; invalid arguments return an error (`ErrNonPositive`, `ErrNotOdd`, `ErrNotBlockStart`, `ErrUnknownMap`). Every iterating function takes a step budget.

| Function | Returns |
|---|---|
| `C(n)` | Standard step: `n/2` for even, `3n+1` for odd `n ≥ 1` |
| `T(n)` | Accelerated step `(3n+1)/2^v₂(3n+1)` for odd `n ≥ 1` |
| `V2(m)` | `v₂(m)` — the exponent of the largest power of 2 dividing `m ≥ 1` |
| `R(n)` | `r(n) = v₂(n+1)` for odd `n` — the number of trailing 1 bits |
| `Analyze(n, map, budget)` | Trajectory metrics for `Standard` or `Accelerated` |
| `DetectCycle(n, map, budget)` | Exact cycle detection (Brent's algorithm): entry index, length, minimum element, trivial-cycle flag |
| `Block(y)` | Transition between states with `r = 1`: `a`, `z`, `q`, `u`, `w = 2·3^(q−1)·u − 1`, number of `T` steps |

Mapping to the metrics of HANDOFF.md (section 10):

| Metric | Field |
|---|---|
| `total_stopping_time` | `Analyze(n, Standard, …).StoppingTime` |
| `odd_stopping_time` | `Analyze(n, Accelerated, …).StoppingTime` |
| `first_descent_time` | `Analyze(n, Standard, …).FirstDescentTime` |
| `odd_first_descent_time` | `Analyze(n, Accelerated, …).FirstDescentTime` |
| `peak_value`, `peak_time` | `PeakValue`, `PeakTime` (first time the peak is reached) |
| `peak_ratio` | `PeakRatio()` — exact `big.Rat` fraction |
| `trajectory_length` | `Steps` — number of computed steps (one fewer than states) |
| `macrocycle_length` | `Block(y).Steps` — number of `T` steps from `y` to `w` (equals `q`) |
| `cycle_candidate` | `DetectCycle(…)`: `Found` and `Trivial = false` |

`StoppingTime` and `FirstDescentTime` carry a value only together with the `Reached1` and `Descended` flags; otherwise the event did not happen within the budget.

### Package `ledger`

Append-only discovery ledger (HANDOFF.md, sections 9, 10): one JSON object per line (JSON Lines).

| Function | What it does |
|---|---|
| `NewWriter(w, last)` | Creates a writer on a stream; `last` is the final existing record to continue after, or `nil` for a new ledger |
| `Writer.Append(r)` | Validates the record, fills `schema`, `seq`, `prev_hash`, `hash` and writes one line. After a write error later calls return `ErrWriterFailed` |
| `ReadAll(r)` | Reads the ledger and verifies every line; returns the records before the first error, with the line number |
| `Reproduce(r)` | Recomputes the record value with the `collatz` package and compares it with the stored one |

Record fields: `schema`, `seq`, `prev_hash`, `recorded_at` (UTC), `start`, `map` (`standard` / `accelerated`), `metric` (section 10 metrics except `compute_cost` and `novelty_score`), `value`, `budget`, `status` (`empirical` / `candidate` / `counterexample` / `formally_proven`), `compute_cost`, `organism` (ID, genome hash and version, generation, parents, seed), `verifications`, `hash`.

- `start` and `value` are decimal strings without sign or leading zeros; `peak_ratio` is a reduced fraction `p/q`; for `cycle_candidate` the value is the cycle length.
- `hash` is the SHA-256 of the line bytes with an empty `hash` field; `hash` is always the last field. Any change to a line's bytes, removed or reordered lines inside the ledger, and a cut-off last line are detected on read.
- Limitation: removing whole lines from the end, or rewriting a line together with all lines after it, is not detected without an external anchor — the last `seq` and `hash` stored outside the ledger file.
- Status `counterexample` is allowed only for `cycle_candidate`.

### Package `vm`

Virtual machine that runs organism genomes: linear register bytecode over big integers. Full description of instructions, costs and limits: [docs/vm.md](docs/vm.md) (Ukrainian).

- `Run(prog, limits, costs, state, rng)` executes a program once and returns the halt reason, steps, fuel used, submitted numbers (`SUBMIT`) and registers.
- 16 `big.Int` registers, persistent organism memory between runs (`State`), `r0` holds the organism's age at start.
- Any instruction sequence is a valid program; an instruction's price grows with operand size; limits: fuel, steps, value size in bits, number of `SUBMIT`s.
- The package has no access to files, network, the ledger or the evaluator.

### Package `genome`

Organism genomes — programs for `vm` (HANDOFF.md, sections 5, 6.1).

| Function | What it does |
|---|---|
| `Random(cfg, rng)` | Random canonical genome with length from `MinLen` to `InitMaxLen` |
| `Mutate(parent, cfg, rng)` | Mutated child copy and the list of mutations (kind, position, length); the parent is not changed |
| `Encode()` / `Decode(data)` | Binary format: a version byte, then 12 bytes per instruction |
| `Hash()` | SHA-256 of the encoded genome |
| `String()` | Disassembly, one instruction per line |
| `Validate(cfg)`, `Config.Validate()` | Checks that a genome is canonical and a configuration is consistent |

Mutation kinds: `point` (opcode), `operand` (register), `constant` (step ±1..8 or a new value), `insert`, `delete`, `duplicate` (segment up to `MaxDupLen`). A kind is drawn in proportion to its weight among the applicable ones (no insert or duplicate at `MaxLen`, no delete at `MinLen`). The first mutation is mandatory, each further one follows with probability `ContinueProb`, at most `MaxMutations`. Defaults are in `DefaultConfig`.

### Layout

| Path | Purpose |
|---|---|
| `collatz/` | Mathematical core: functions, metrics, cycle detector, block transition, tests |
| `ledger/` | Discovery ledger: record format, verified writing and reading, reproduction, tests |
| `vm/` | Organism virtual machine, tests and fuzz test |
| `genome/` | Genomes: generation, mutation, hash, serialization, tests |
| `docs/vm.md` | VM instructions, costs and limits |
| `HANDOFF.md` | Concept, mathematical definitions, architecture and phase plan |
| `TODO.md` | Work items and their history |
| `go.mod` | Go module `github.com/andysu/colatz-game` |
