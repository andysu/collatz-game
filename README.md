# CAL — Collatz Artificial Life

[Українська](#українська) · [English](#english)

## Українська

Замкнене цифрове середовище, у якому популяція програм-організмів еволюційно шукає алгоритмічні способи дослідження гіпотези Коллатца: рекорди траєкторій, гіпотези, контрприклади та кандидатні докази для незалежної перевірки.

### Стан

Реалізовано фазу 0 (математичне ядро та журнал відкриттів) і фазу 1 (перший живий світ: віртуальна машина організмів, геноми з мутаціями, довірений оцінювач, екосистема, запуск без інтерфейсу `cmd/cal` і веб-спостерігач). Фаза 2 (еволюція та вимір прогресу): готовий ряд метрик стану процесу й список кандидатів; решту фази призупинено. Фаза 3 — перехід на архітектуру CAL v1: [docs/ARCH.md](docs/ARCH.md) (архітектура), [docs/TRY.md](docs/TRY.md) (початкові дослідницькі напрями й алгоритми-засновники); закони першої версії погоджуються по одному. Початкова концепція, за якою зроблено фази 0–2, — [HANDOFF.md](HANDOFF.md) (історичний документ); план робіт — [TODO.md](TODO.md).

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
| `OpenFile(path)` | Відкриває або створює журнал на диску, перевіряє всі записи та зовнішній якір `<path>.head`, повертає наявні записи |
| `File.Append(r)` | Додає запис, виконує `fsync` журналу й атомарно оновлює якір; якщо рядок записано, але не збережено надійно, повертає запис з `ErrNotDurable` і більше не приймає записів |

Поля запису: `schema`, `seq`, `prev_hash`, `recorded_at` (UTC), `start`, `map` (`standard` / `accelerated`), `metric` (метрики розд. 10, крім `compute_cost` і `novelty_score`), `value`, `budget`, `status` (`empirical` / `candidate` / `counterexample` / `formally_proven`), `compute_cost`, `organism` (ідентифікатор, hash і версія геному, покоління, батьки, seed), `verifications`, `hash`.

- `start` і `value` — десяткові рядки без знака й провідних нулів; `peak_ratio` — нескоротний дріб `p/q`; для `cycle_candidate` значення — довжина циклу.
- `hash` — SHA-256 байтів рядка з порожнім полем `hash`; поле `hash` завжди останнє. Будь-яка зміна байтів рядка, видалення чи перестановка рядків усередині журналу та обрізаний останній рядок виявляються під час читання.
- Якір `<path>.head` містить кількість записів і hash останнього. `OpenFile` виявляє видалені з кінця рядки, переписаний хвіст, відсутній або пошкоджений якір; рівно один незаякорений запис (збій між записом рядка й оновленням якоря) приймається.
- Обмеження: якір лежить поруч із журналом і не підписаний — захищає від випадкових пошкоджень, а не від навмисної заміни обох файлів. Рядок, обірваний посередині, не відновлюється автоматично.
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

### Пакет `evaluator`

Довірений оцінювач (HANDOFF.md, розд. 7, 9): вимірює числа, подані організмами, нараховує вартість, веде рекорди по нішах і записує нові рекорди в журнал.

- `New(cfg, sink, now, prior)` — `sink` приймає записи (`*ledger.File` або `*ledger.Writer`), `prior` — наявні записи журналу, з яких відновлюються найкращі значення.
- `Evaluate(submission)` повертає `Outcome{Cost, Reward, Records, Undescended}`. `Undescended` позначає непарне `n > 1`, стандартна траєкторія якого не опустилася нижче `n` за бюджет кроків, — кандидата на повторну перевірку з більшим бюджетом (не контрприклад). Вартість списується завжди; при помилці `Outcome` теж треба застосувати — `Reward` і `Records` відповідають рівно тим записам, що дійшли до журналу.
- Оцінюються лише непарні числа (для парного `n` перший спуск завжди 1, решта метрик зводиться до непарної частини); парне чи недодатне подання коштує `CostBase`.
- Метрики: `first_descent_time`, `odd_first_descent_time`, `total_stopping_time`, `peak_ratio`. Рекорд — лише коли значення остаточне (спуск відбувся / траєкторія дійшла до 1) і строго кращий за поточний у ніші «метрика + бітова довжина / `BucketBits`». Значення 0 кроків і `peak_ratio ≤ 1` не нагороджуються.
- Вартість: `CostBase + CostPerWordStep × (кроки стандартної + прискореної траєкторії) × слова піку`. Нагорода: `RecordReward` за рекорд. Кожен рекорд перед записом перевіряється через `ledger.Reproduce`.

| Параметр | За замовчуванням |
|---|---|
| `budget` | 20 000 кроків |
| `bucket_bits` | 1 |
| `cost_base` | 10 |
| `cost_per_word_step` | 1 |
| `record_reward` | 5 000 |

### Пакет `ecosystem`

Світ CAL (HANDOFF.md, розд. 4, 5, 7): тороїдальне поле, у кожній клітинці не більше одного організму.

- `New(cfg, evaluator, events)` розміщує `InitialPopulation` випадкових засновників у випадкових клітинках. `Step()` виконує один тік, `Stats()`, `Organisms()`, `At(x, y)` і `StateHash()` дають стан світу.
- Тік: організми, живі на початку тіку, діють за зростанням ID. Кожен сплачує утримання, виконує геном у VM (паливо не більше за енергію), його подані числа оцінює `evaluator`, поки є енергія. Загибель — енергія 0 або вік `MaxAge`. При енергії ≥ `ReproduceThreshold` нащадок з мутованим геномом і половиною енергії з'являється у випадковій вільній сусідній клітинці (`moore` — 8 сусідів, `von_neumann` — 4).
- Іммігранти: якщо наприкінці тіку популяція менша за `MinPopulation`, у випадкові вільні клітинки додаються нові випадкові засновники з `InitialEnergy` (0 вимикає).
- Енергія не стає від'ємною, а баланс точний: енергія живих = початкова + іммігранти + нагороди − витрати − енергія загиблих.
- Однакові конфігурація, seed і стан оцінювача дають однакову послідовність станів; `StateHash` — SHA-256 стану світу без рекордів оцінювача (вони відновлюються з журналу відкриттів).
- Журнал подій JSON Lines (`NewJSONLSink`), окремий від журналу відкриттів: `found`, `immigrate`, `birth` (зі списком мутацій), `death` (причина `energy` або `age`), `record` (посилання на запис журналу відкриттів), `candidate` (нове число, що не спустилося за бюджет оцінювача; поле `number`). Кожен родовід веде до засновника або іммігранта.
- Лічильники стану процесу в `Stats`: подання (`submissions`), нові непарні числа (`new_numbers`), кандидати (`candidates`), найбільша бітова довжина поданого непарного числа, тік останнього рекорду. «Нове» — не серед `seen_capacity` останніх різних поданих чисел. Найстаріші забуваються, тож число, подане знову після витіснення, рахується новим (і кандидат може повторитися). Зберігаються 64-бітні хеші: нове число помилково вважається баченим з імовірністю порядку N·k/2^64 за запуск (k — ємність, N — кількість нових чисел; ≈6·10^-5 для k = 2^20, N = 2^30). В організмі — кількість його подань (`Submitted`) і позначка іммігранта (`Immigrant`).

| Параметр | За замовчуванням |
|---|---|
| `width` × `height` | 32 × 32 |
| `neighbourhood` | `moore` |
| `initial_population` | 256 |
| `min_population` | 64 |
| `initial_energy` | 50 000 |
| `upkeep` | 50 за тік |
| `reproduce_threshold` | 100 000 |
| `max_age` | 1 000 тіків |
| `seen_capacity` | 1 048 576 чисел (не більше 2^22) |
| `vm` | паливо 10 000, кроки 10 000, 4 096 біт, 4 подання, 8 комірок пам'яті |

Запуски на 5000 тіків (значення за замовчуванням і ще 9 наборів нагород, порогів, утримання, віку й ширини ніш): популяція тримається на 64 переважно завдяки іммігрантам, нащадки є лише на початку (до кінця запуску живих нащадків не лишається), нові рекорди припиняються приблизно до 1000-го тіку. Зміна чисел цього не виправляє — потрібна інша модель нагород.

### Запуск (`cmd/cal`, пакет `runner`)

```bash
go run ./cmd/cal -ticks 5000
```

- `-config файл.json` — конфігурація; у файлі досить указати лише змінені значення, решта береться за замовчуванням. Невідомі поля, зайві дані й некоректні значення відхиляються. `-print-config` виводить повну конфігурацію (зручно як шаблон).
- `-serve 127.0.0.1:порт` вмикає веб-спостерігач (див. нижче). `-ticks N`, `-seed S` перекривають значення з конфігурації; `-every N` — рядок прогресу кожні N тіків (0 — без прогресу); `-runs тека` — куди писати результати (за замовчуванням `runs`).
- Результати: `runs/<seed>-<UTC-час>/` (при збігу назви — суфікс `-2`, `-3`, …): `config.json` (фактична конфігурація), `ledger.jsonl` і `ledger.jsonl.head` (журнал відкриттів з якорем), `events.jsonl` (журнал подій), `metrics.jsonl` (стан процесу), `candidates.jsonl` (кандидати), `summary.json` (підсумок: причина зупинки, лічильники, родини, найбільше покоління, ніші). Тека `runs/` не потрапляє в Git.
- `metrics.jsonl` — рядок на тіку 0, кожні `metrics_every` тіків (за замовчуванням 100; 0 — лише тік 0 і зупинка) і при зупинці: популяція, родини, найбільше покоління, живі засновники, іммігранти й організми, що подавали числа, енергія, рекорди, ніші, кандидати, найбільша бітова довжина, тіків від останнього рекорду; у `window` — що сталося з попереднього рядка (народження, загибелі, іммігранти, подання, нові числа, кандидати, рекорди, нагороди, витрати, енергія іммігрантів і загиблих; зміна `alive_energy` між рядками дорівнює `immigration + rewards − costs − dissipated`). Ряд показує перебіг запуску й тоді, коли рекордів немає.
- `candidates.jsonl` — нові непарні числа, стандартна траєкторія яких не опустилася нижче початкового числа за бюджет оцінювача: тік, число, бюджет, організм, хеш геному. Це не контрприклади, а числа для повторної перевірки з більшим бюджетом.
- Зупинка: усі тіки, вимирання популяції або Ctrl+C (після поточного тіку, підсумок записується; другий Ctrl+C завершує процес одразу).
- Коди виходу: 0 — виконано, 1 — помилка запуску, 2 — некоректні прапорці чи конфігурація, 130 — перервано.
- Конфігурація має розділи `ticks`, `metrics_every`, `world` (параметри `ecosystem`, зокрема `vm`, `vm_costs`, `genome`) і `evaluator`. Окрім окремих меж, обмежено пам'ять повного поля: `width×height×max_len ≤ 2^25`, `width×height×mem_size ≤ 2^22`, `width×height×mem_size×max_bits ≤ 2^33`.

### Веб-спостерігач (пакет `visualizer`)

```bash
go run ./cmd/cal -serve 127.0.0.1:8080 -ticks 5000
```

Сторінка `http://127.0.0.1:8080/` показує світ під час запуску; після завершення — фінальний стан, доки не натиснути Ctrl+C. Між тіками за замовчуванням 100 мс (`-tick-delay`, наприклад `-tick-delay 0`).

- Поле: клітинка з рамкою — організм, колір — родина (засновник), яскравість — енергія відносно порога розмноження. Клік або стрілки й Enter вибирають клітинку; праворуч — деталі організму й код геному, крапкою позначено його родину.
- Лічильники світу, таблиця рекордів (останні 100, найновіші зверху), стрічка подій (останні 150), кнопка «Призупинити оновлення».
- Світла й темна теми за налаштуванням системи; без зовнішніх ресурсів; підтримувані ширини від 768 px (на 375 px таблиця рекордів прокручується вбік).
- Сервер слухає лише `127.0.0.1`, приймає запити тільки з Host `127.0.0.1:порт` або `localhost:порт` і нічого у світі не змінює. API (GET): `/api/state`, `/api/organism/{id}`, `/api/records`, `/api/events`, `/api/stream` (SSE, не частіше ніж раз на 100 мс).
- Пам'ять VM організмів сторінка не показує: її змінює горутина симуляції.

### Структура

| Шлях | Призначення |
|---|---|
| `collatz/` | Математичне ядро: функції, метрики, детектор циклів, блоковий перехід, тести |
| `ledger/` | Журнал відкриттів: формат запису, запис і читання з перевіркою, відтворення, тести |
| `vm/` | Віртуальна машина організмів, тести й fuzz-тест |
| `genome/` | Геноми: генерація, мутації, hash, серіалізація, тести |
| `evaluator/` | Довірений оцінювач: метрики, ніші, вартість, нагороди, тести |
| `ecosystem/` | Світ: поле, тік, енергія, розмноження, іммігранти, журнал подій, тести |
| `runner/` | Конфігурація JSON і запуск світу з записом результатів, тести |
| `cmd/cal/` | Команда запуску (без інтерфейсу або з веб-спостерігачем), тести |
| `visualizer/` | Веб-спостерігач: сервер, API, SSE, сторінка (`static/`), тести |
| `docs/vm.md` | Інструкції, вартість і ліміти VM |
| `HANDOFF.md` | Початкова концепція фаз 0–2 (історичний документ) |
| `docs/ARCH.md` | Архітектура CAL v1: погоджені принципи й пропозиції |
| `docs/TRY.md` | Початкові дослідницькі напрями, гіпотези й алгоритми-засновники |
| `TODO.md` | Пункти роботи та їхня історія |
| `go.mod` | Go-модуль `github.com/andysu/collatz-game` |

## English

A closed digital environment in which a population of program organisms evolves algorithmic ways to study the Collatz conjecture: trajectory records, conjectures, counterexamples and candidate proofs for independent verification.

### Status

Phase 0 (mathematical core and discovery ledger) and phase 1 (first living world: organism virtual machine, genomes with mutations, trusted evaluator, ecosystem, headless runner `cmd/cal` and web observer) are done. Phase 2 (evolution and progress measurement): the process metrics series and the candidate list are ready; the rest of the phase is suspended. Phase 3 moves to the CAL v1 architecture: [docs/ARCH.md](docs/ARCH.md) (architecture) and [docs/TRY.md](docs/TRY.md) (initial research directions and founder algorithms), both in Ukrainian; the laws of the first version are agreed one at a time. The original concept behind phases 0–2 is [HANDOFF.md](HANDOFF.md) (historical, Ukrainian); the work plan is [TODO.md](TODO.md) (Ukrainian).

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
| `OpenFile(path)` | Opens or creates a ledger on disk, verifies every record and the external anchor `<path>.head`, returns the existing records |
| `File.Append(r)` | Appends a record, `fsync`s the ledger and atomically updates the anchor; if the line was written but not made durable, returns the record with `ErrNotDurable` and accepts no further records |

Record fields: `schema`, `seq`, `prev_hash`, `recorded_at` (UTC), `start`, `map` (`standard` / `accelerated`), `metric` (section 10 metrics except `compute_cost` and `novelty_score`), `value`, `budget`, `status` (`empirical` / `candidate` / `counterexample` / `formally_proven`), `compute_cost`, `organism` (ID, genome hash and version, generation, parents, seed), `verifications`, `hash`.

- `start` and `value` are decimal strings without sign or leading zeros; `peak_ratio` is a reduced fraction `p/q`; for `cycle_candidate` the value is the cycle length.
- `hash` is the SHA-256 of the line bytes with an empty `hash` field; `hash` is always the last field. Any change to a line's bytes, removed or reordered lines inside the ledger, and a cut-off last line are detected on read.
- The anchor `<path>.head` holds the record count and the hash of the last record. `OpenFile` detects lines removed from the end, a rewritten tail, and a missing or damaged anchor; exactly one unanchored record (a crash between writing a line and updating the anchor) is accepted.
- Limitations: the anchor sits next to the ledger and is not signed — it protects against accidental damage, not a deliberate replacement of both files. A line cut off in the middle is not repaired automatically.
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

### Package `evaluator`

Trusted evaluator (HANDOFF.md, sections 7, 9): measures numbers submitted by organisms, charges the cost, keeps per-niche records and writes new records to the ledger.

- `New(cfg, sink, now, prior)` — `sink` receives records (`*ledger.File` or `*ledger.Writer`), `prior` are the existing ledger records from which the best values are rebuilt.
- `Evaluate(submission)` returns `Outcome{Cost, Reward, Records, Undescended}`. `Undescended` marks an odd `n > 1` whose standard trajectory did not go below `n` within the step budget — a candidate for a recheck with a larger budget (not a counterexample). The cost is always charged; on error the `Outcome` must still be applied — `Reward` and `Records` match exactly the records that reached the ledger.
- Only odd numbers are measured (for even `n` the first descent is always 1 and the other metrics reduce to the odd part); an even or non-positive submission costs `CostBase`.
- Metrics: `first_descent_time`, `odd_first_descent_time`, `total_stopping_time`, `peak_ratio`. A record is set only when the value is final (the descent happened / the trajectory reached 1) and strictly better than the current one in the niche "metric + bit length / `BucketBits`". Zero-step values and `peak_ratio ≤ 1` are not rewarded.
- Cost: `CostBase + CostPerWordStep × (standard + accelerated steps) × peak words`. Reward: `RecordReward` per record. Every record is checked with `ledger.Reproduce` before it is written.

| Parameter | Default |
|---|---|
| `budget` | 20,000 steps |
| `bucket_bits` | 1 |
| `cost_base` | 10 |
| `cost_per_word_step` | 1 |
| `record_reward` | 5,000 |

### Package `ecosystem`

The CAL world (HANDOFF.md, sections 4, 5, 7): a toroidal field where every cell holds at most one organism.

- `New(cfg, evaluator, events)` places `InitialPopulation` random founders on random cells. `Step()` runs one tick; `Stats()`, `Organisms()`, `At(x, y)` and `StateHash()` expose the world state.
- A tick: organisms alive at its start act in ID order. Each pays upkeep, runs its genome in the VM (fuel at most its energy), and its submissions are judged by the `evaluator` while it has energy. Death: energy 0 or age `MaxAge`. With energy ≥ `ReproduceThreshold` a child with a mutated genome and half of the energy appears on a random free neighbouring cell (`moore` — 8 neighbours, `von_neumann` — 4).
- Immigrants: when the population at the end of a tick is below `MinPopulation`, new random founders with `InitialEnergy` are placed on random free cells (0 disables this).
- Energy never goes negative and the balance is exact: alive energy = initial + immigrants + rewards − costs − energy of the dead.
- The same configuration, seed and evaluator state give the same sequence of states; `StateHash` is a SHA-256 of the world state without the evaluator records (they are rebuilt from the discovery ledger).
- JSON Lines event log (`NewJSONLSink`), separate from the discovery ledger: `found`, `immigrate`, `birth` (with the list of mutations), `death` (cause `energy` or `age`), `record` (reference to the discovery ledger record), `candidate` (a new number that did not descend within the evaluator budget; field `number`). Every lineage leads to a founder or an immigrant.
- Process counters in `Stats`: submissions (`submissions`), new odd numbers (`new_numbers`), candidates (`candidates`), the largest bit length of a submitted odd number, the tick of the last record. "New" means not among the `seen_capacity` most recent distinct submitted numbers. The oldest are forgotten, so a number submitted again after eviction counts as new (and a candidate may repeat). 64-bit hashes are stored: a new number is wrongly taken as seen with probability of order N·k/2^64 per run (k — capacity, N — number of new numbers; ≈6·10^-5 for k = 2^20, N = 2^30). Each organism has its submission count (`Submitted`) and an immigrant flag (`Immigrant`).

| Parameter | Default |
|---|---|
| `width` × `height` | 32 × 32 |
| `neighbourhood` | `moore` |
| `initial_population` | 256 |
| `min_population` | 64 |
| `initial_energy` | 50,000 |
| `upkeep` | 50 per tick |
| `reproduce_threshold` | 100,000 |
| `max_age` | 1,000 ticks |
| `seen_capacity` | 1,048,576 numbers (at most 2^22) |
| `vm` | fuel 10,000, steps 10,000, 4,096 bits, 4 submissions, 8 memory cells |

Runs of 5000 ticks (the defaults and 9 more sets of rewards, thresholds, upkeep, age and niche width): the population stays at 64, mostly through immigrants, descendants appear only early on (none are alive at the end), and new records stop by about tick 1000. Changing the numbers does not fix this; a different reward model is needed.

### Running (`cmd/cal`, package `runner`)

```bash
go run ./cmd/cal -ticks 5000
```

- `-config file.json` — configuration; the file only needs the values it changes, the rest are defaults. Unknown fields, trailing data and invalid values are rejected. `-print-config` prints the full configuration (useful as a template).
- `-serve 127.0.0.1:port` enables the web observer (see below). `-ticks N` and `-seed S` override the configuration; `-every N` prints a progress line every N ticks (0 — none); `-runs dir` sets where results go (default `runs`).
- Results: `runs/<seed>-<UTC time>/` (with a suffix `-2`, `-3`, … if the name exists): `config.json` (effective configuration), `ledger.jsonl` and `ledger.jsonl.head` (discovery ledger with its anchor), `events.jsonl` (event log), `metrics.jsonl` (process state), `candidates.jsonl` (candidates), `summary.json` (summary: stop reason, counters, families, highest generation, niches). The `runs/` directory is not tracked by Git.
- `metrics.jsonl` — a line at tick 0, every `metrics_every` ticks (default 100; 0 — only tick 0 and the stop) and at the stop: population, families, highest generation, living founders, immigrants and organisms that have submitted numbers, energy, records, niches, candidates, largest bit length, ticks since the last record; `window` holds what happened since the previous line (births, deaths, immigrants, submissions, new numbers, candidates, records, rewards, costs, energy of immigrants and of the dead; the change of `alive_energy` between lines equals `immigration + rewards − costs − dissipated`). The series shows the course of a run also when there are no records.
- `candidates.jsonl` — new odd numbers whose standard trajectory did not go below the starting number within the evaluator budget: tick, number, budget, organism, genome hash. These are not counterexamples but numbers for a recheck with a larger budget.
- Stopping: all ticks done, the population died out, or Ctrl+C (after the current tick, the summary is written; a second Ctrl+C terminates at once).
- Exit codes: 0 — done, 1 — run failed, 2 — bad flags or configuration, 130 — interrupted.
- The configuration has the sections `ticks`, `metrics_every`, `world` (`ecosystem` parameters, including `vm`, `vm_costs`, `genome`) and `evaluator`. Besides the individual limits, the memory of a full field is bounded: `width×height×max_len ≤ 2^25`, `width×height×mem_size ≤ 2^22`, `width×height×mem_size×max_bits ≤ 2^33`.

### Web observer (package `visualizer`)

```bash
go run ./cmd/cal -serve 127.0.0.1:8080 -ticks 5000
```

The page `http://127.0.0.1:8080/` shows the world while it runs; after the run it shows the final state until Ctrl+C. The pause between ticks is 100 ms by default (`-tick-delay`, e.g. `-tick-delay 0`).

- Field: an outlined cell is an organism, its colour is the family (founder), its brightness the energy relative to the reproduction threshold. Click, or arrow keys and Enter, select a cell; the detail panel shows the organism and its genome code, and a dot marks its family.
- World counters, the records table (last 100, newest first), the event feed (last 150), a "pause updates" button.
- Light and dark themes follow the system; no external resources; supported widths from 768 px (at 375 px the records table scrolls sideways).
- The server listens on `127.0.0.1` only, accepts only the Host `127.0.0.1:port` or `localhost:port`, and changes nothing in the world. API (GET): `/api/state`, `/api/organism/{id}`, `/api/records`, `/api/events`, `/api/stream` (SSE, at most one message per 100 ms).
- The page does not show the organisms' VM memory: the simulation goroutine changes it.

### Layout

| Path | Purpose |
|---|---|
| `collatz/` | Mathematical core: functions, metrics, cycle detector, block transition, tests |
| `ledger/` | Discovery ledger: record format, verified writing and reading, reproduction, tests |
| `vm/` | Organism virtual machine, tests and fuzz test |
| `genome/` | Genomes: generation, mutation, hash, serialization, tests |
| `evaluator/` | Trusted evaluator: metrics, niches, cost, rewards, tests |
| `ecosystem/` | World: field, tick, energy, reproduction, immigrants, event log, tests |
| `runner/` | JSON configuration and running the world with result files, tests |
| `cmd/cal/` | Run command (headless or with the web observer), tests |
| `visualizer/` | Web observer: server, API, SSE, page (`static/`), tests |
| `docs/vm.md` | VM instructions, costs and limits |
| `HANDOFF.md` | Original concept of phases 0–2 (historical) |
| `docs/ARCH.md` | CAL v1 architecture: agreed principles and proposals |
| `docs/TRY.md` | Initial research directions, hypotheses and founder algorithms |
| `TODO.md` | Work items and their history |
| `go.mod` | Go module `github.com/andysu/collatz-game` |
