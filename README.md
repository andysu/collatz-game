# CAL — Collatz Artificial Life

[Українська](#українська) · [English](#english)

## Українська

Замкнене цифрове середовище, у якому популяція програм-організмів еволюційно шукає алгоритмічні способи дослідження гіпотези Коллатца: рекорди траєкторій, гіпотези, контрприклади та кандидатні докази для незалежної перевірки.

### Стан

Реалізовано фазу 0 (математичне ядро та журнал відкриттів) і фазу 1 (перший живий світ: віртуальна машина організмів, геноми з мутаціями, довірений оцінювач, екосистема, запуск без інтерфейсу `cmd/cal` і веб-спостерігач). Фаза 2 (еволюція та вимір прогресу): готовий ряд метрик стану процесу й список кандидатів; решту фази призупинено. Фаза 3 — перехід на архітектуру CAL v1: [docs/ARCH.md](docs/ARCH.md) (архітектура), [docs/TRY.md](docs/TRY.md) (початкові дослідницькі напрями й алгоритми-засновники); закони першої версії погоджено; реалізовано місця популяції, двофазний тік, життєвий цикл і економіку (пункт 8.8), інфраструктуру завдань і сімейства C1, S1, S3 (пункт 8.9.1), C5, S2, R2 (пункт 8.9.2) і P1 (пункт 8.9.3), знімки стану й продовження запуску (пункт 8.10.1), FREEZE і напівавтоматичний режим (пункт 8.10.2), гілки експериментів (пункт 8.10.3). Початкова концепція, за якою зроблено фази 0–2, — [HANDOFF.md](HANDOFF.md) (історичний документ); план робіт — [TODO.md](TODO.md).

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

- `Run(prog, limits, costs, state, rng)` виконує програму один раз і повертає причину зупинки, кроки, витрачене паливо, подані числа (`SUBMIT`) і регістри. `RunEnv(…, env)` додає світ через інтерфейс `Env`: інструкції `TASK` (запит завдання), `ANSWER` (відповідь), `ENERGY` (власна енергія на початку тіку) і `LEVEL` (відкритий рівень сімейства); ціни запиту й перевірки списуються з палива.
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

Види мутацій: `point` (опкод), `operand` (регістр), `constant` (крок ±1..8 або нове значення), `insert`, `delete`, `duplicate` (фрагмент до `MaxDupLen`). Вид обирається пропорційно вагам серед застосовних (на `MaxLen` немає вставки й дублювання, на `MinLen` — видалення). Кількість мутацій нащадка має розподіл Пуассона із середнім `MutationRate` (за замовчуванням 1, не більше `MaxMutations`), тож близько 37 % нащадків — точні копії. Ваги за замовчуванням: `point`, `operand`, `constant`, `delete` по 0.2, `insert` 0.12, `duplicate` 0.08 (зростання й скорочення довжини врівноважені). Значення за замовчуванням — `DefaultConfig`.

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

Світ CAL (`docs/ARCH.md` 12.6, 14.5, 17.1, 28.0): популяція з не більше ніж `slots` місць. Місце — лише номер у популяції: геометрії немає, і на життя воно не впливає (поле спостерігача — проєкція номерів місць).

- `New(cfg, evaluator, events)` розміщує `InitialPopulation` випадкових засновників на випадкових місцях. `Step()` виконує один тік, `Stats()`, `Organisms()`, `At(slot)` і `StateHash()` дають стан світу.
- Тік має дві фази. *Виконання*: кожен організм, живий на початку тіку, сплачує утримання (`upkeep` + `genome_upkeep` × довжина геному + `memory_upkeep` за кожні 64 біти постійної пам'яті, пропорційно бітам) і виконує геном у VM (паливо не більше за енергію); запуск залежить лише від стану самого організму, тож порядок запусків не впливає на результат. *Фіксація* за зростанням ID: пул завдань тіку ділиться між правильними відповідями (див. нижче); подані числа оцінює `evaluator`, поки є енергія (оцінку оплачує той, хто подає; однаковий рекорд дістається меншому ID); потім загибелі (енергія 0 або вік `max_age`); потім народження; наприкінці енергія понад `energy_cap` × `reproduce_threshold` розсіюється.
- Народження: при енергії ≥ `reproduce_threshold` батько платить `birth_cost` + `copy_cost` × довжина геному, нащадок отримує частку `child_share` решти й з'являється на випадковому вільному місці. Без вільного місця народження не відбувається, батько нічого не платить, подія рахується в `failed_births`. Мутації нащадка залежать лише від seed світу, ID батька й номера народження.
- Іммігранти лише для тестів: якщо наприкінці тіку популяція менша за `MinPopulation`, на випадкові вільні місця додаються нові випадкові засновники з `InitialEnergy` (за замовчуванням 0 — вимкнено; нові організми виникають лише через народження).
- Завдання (`docs/ARCH.md` 22.7, пакет `tasks`): організм запитує екземпляр сімейства й рівня інструкцією `TASK` (ціна `request_price`, не більше `max_tasks` запитів за запуск, відмовлені теж) і відповідає `ANSWER` (ціна `verify_price` сімейства × рівень). Правильність перевіряється одразу. Винагороду дає лише новий екземпляр: правильна відповідь на екземпляр, уже оплачений у цьому запуску, має код «відомо» й не оплачується (світ пам'ятає `answered_capacity` останніх оплачених екземплярів, найстаріші забуваються); якщо той самий новий екземпляр в одному тіку розв'язали кілька організмів, його отримує менший ID. У фазі фіксації пул `pool` ділиться між сімействами за вагами `family_weights`, а всередині сімейства — між новими правильними відповідями пропорційно рівню, не більше `reward_cap` × рівень на відповідь; невикористане не переноситься. P1 оплачується не з пулу, а фіксованою сумою `certificate_reward` за кожен новий сертифікований клас (винагорода за відкриття, як рекорди); вага P1 лише вмикає сімейство. Сертифіковані класи світ пам'ятає без забування. Рівень l — числа довжиною 8·l біт; на початку відкрито рівень 1, наступний відкривається, коли за `level_window` тіків серед щонайменше `level_min_attempts` відповідей на найвищому відкритому рівні частка правильних перевищує `level_up_percent` (до `max_level`). Лічильники сімейств — у `Stats.Tasks`; події `reward` (кожна оплачена відповідь) і `level` (відкрито рівень).
- Енергія не стає від'ємною, а баланс точний: енергія живих = початкова + іммігранти + нагороди за відкриття (рекорди й сертифікати P1) + виплати пулу − витрати − енергія загиблих − переповнення; витрати = обчислення + утримання + пам'ять + перевірка + запити + народження (окремі лічильники в `Stats`).
- Однакові конфігурація, seed і стан оцінювача дають однакову послідовність станів; `StateHash` — SHA-256 стану світу без рекордів оцінювача (вони відновлюються з журналу відкриттів).
- Журнал подій JSON Lines (`NewJSONLSink`), окремий від журналу відкриттів: `found`, `immigrate`, `birth` (зі списком мутацій; порожній для точної копії), `death` (причина `energy` або `age` і підсумки життя `life`: народження, рекорди, подання, зароблена енергія, нащадки), `record` (посилання на запис журналу відкриттів), `candidate` (нове число, що не спустилося за бюджет оцінювача; поле `number`). Кожен родовід веде до засновника або іммігранта.
- Лічильники стану процесу в `Stats`: подання (`submissions`), нові непарні числа (`new_numbers`), кандидати (`candidates`), найбільша бітова довжина поданого непарного числа, тік останнього рекорду, невдалі народження, загибелі від віку. «Нове» — не серед `seen_capacity` останніх різних поданих чисел. Найстаріші забуваються, тож число, подане знову після витіснення, рахується новим (і кандидат може повторитися). Зберігаються 64-бітні хеші: нове число помилково вважається баченим з імовірністю порядку N·k/2^64 за запуск (k — ємність, N — кількість нових чисел; ≈6·10^-5 для k = 2^20, N = 2^30). В організмі — кількість його подань (`Submitted`), зароблена енергія (`Earned`), кількість нащадків (`Children`) і позначка іммігранта (`Immigrant`).

| Параметр | За замовчуванням |
|---|---|
| `slots` | 1 024 |
| `initial_population` | 256 |
| `min_population` | 0 (іммігрантів немає) |
| `initial_energy` | 50 000 |
| `upkeep` | 50 за тік |
| `genome_upkeep` | 1 за інструкцію за тік |
| `memory_upkeep` | 1 за 64 біти за тік |
| `reproduce_threshold` | 100 000 |
| `birth_cost` + `copy_cost` | 1 000 + 10 за інструкцію |
| `child_share` | 0.5 |
| `energy_cap` | 4 пороги розмноження |
| `max_age` | 1 000 тіків |
| `seen_capacity` | 1 048 576 чисел (не більше 2^22) |
| `vm` | паливо 10 000, кроки 10 000, 4 096 біт, 4 подання, 8 комірок пам'яті |
| `tasks` | пул 50 000 за тік; ваги C1, C5, S1, S2, S3, R2, P1 по 1 (P1 у поділі пулу не бере участі); сертифікат P1 — 5 000; запит 20; перевірка 5 × рівень для кожного сімейства; `reward_cap` 5 000 × рівень; 4 завдання за запуск; рівні до 64; вікно 100 тіків, 50 відповідей, понад 50 %; пам'ять на 2^20 оплачених екземплярів |

Економічні значення — точки відліку для калібрування. Запуски на значеннях за замовчуванням (seed 1, 2, 3): популяція з випадкових засновників вимирає між 1000-м і 1181-м тіком; жодної правильної відповіді на завдання, виплат пулу немає, доходи — лише рекорди. Світ із двох засновників, написаних уручну для C1 (тест `TestSolversLiveOnThePool`), живе з пулу 300 тіків, народжує нащадків і відкриває рівні C1. Засновники-алгоритми — пункт 8.13.

Попередня модель (тороїдальне поле з іммігрантами, до пункту 8.8): у запусках на 5000 тіків популяція трималася на 64 переважно завдяки іммігрантам, нові рекорди припинялися приблизно до 1000-го тіку.

### Пакет `tasks`

Реєстр сімейств завдань CAL v1 (`docs/ARCH.md` 22.7): код ядра, що створює екземпляри й перевіряє відповіді; організми його не бачать. Рівень l — числа довжиною 8·l біт. Екземпляр задається потоком, що залежить лише від seed світу, сімейства, рівня, організму, тіку й номера запиту, тож не залежить від порядку запусків.

| ID | Сімейство | Параметри | Відповідь |
|---|---|---|---|
| 1 | C1 | непарне n | σ(n) = min{k ≥ 1 : C^k(n) < n} |
| 2 | C5 | непарне n ≡ 1 mod 4 (r(n) = 1) | блок (a, q, w): a = v₂(3n+1), z = T(n), z+1 = 2^q·u з непарним u, w = 2·3^(q−1)·u − 1 — наступний непарний стан з r = 1 (`collatz.Block`) |
| 3 | S1 | n, k = 8·l | вектор парностей n на k кроків відображення Терраса (x/2 або (3x+1)/2): біт i — парність T^i(n) |
| 4 | S2 | c, k = 8·l (0 ≤ c < 2^k) | (o, b): T^k(n) = (3^o·n + b)/2^k для всіх n ≡ c mod 2^k (T — відображення Терраса, o — кількість непарних кроків) |
| 5 | S3 | m | непарне x з (3x+1)/2 = m (існує, лише якщо m ≡ 2 mod 3), інакше 0 |
| 6 | R2 | base (b = 8·l біт, молодша половина нульова), τ(b) = 3b | непарне n зі старшою половиною base (base ≤ n < base + 2^(b/2)) і σ(n) ≥ τ(b); молодшу половину добирає організм |
| 7 | P1 | найбільша глибина 8·l | сертифікат спуску (c, m, j, v, N) класу c mod 2^m: v — вектор парностей c на j кроків Терраса з o одиницями, 3^o < 2^j, N = ⌊b/(2^j − 3^o)⌋ + 1 (найменший поріг; b з формули S2), кожне n класу з 1 < n < N спускається (перевіряється напряму) |

Поріг τ(b) = 3b підібрано за замірами: розв'язок мають 5 з 8 можливих старших половин 8-бітних чисел, 118 зі 128 для 16 біт і всі для 24 біт; випадкова непарна молодша половина досягає порогу з імовірністю 9 %, 2,4 % і 1 %. Для 64, 128 і 256 біт пошук серед молодших половин із довгим хвостом одиниць розв'язав усі 40 перевірених екземплярів, тоді як самі одиниці не проходять приблизно для половини. Спільне завдання «будь-яке нове число» відкинуто: числа з довгим хвостом одиниць проходять поріг за будь-яких старших бітів, і лічильник отримував би винагороду без пошуку. Відповіді C5 і S2 на високих рівнях можуть бути довшими за `vm.max_bits`; такі екземпляри розв'язати неможливо. P1 приймає лише канонічну форму сертифіката: m = j, а j — перший крок, на якому 3^o < 2^j. Підклас c mod 2^m з m > j має той самий сертифікат, що й предок c mod 2^j, і без цієї умови один клас дав би 2^(m−j) винагород; канонічні класи не перетинаються й на кожній глибині їх скінченно: 1, 1, 0, 1, 2, 0, 3, 7, 0, 12, 0, 30 для j = 1…12, а ті, що до глибини 8, лишають без сертифіката 19 зі 128 непарних класів mod 2^8 (14,8 %, `docs/TRY.md` розд. 4). Поріг теж канонічний — найменший можливий, бо більший лише додав би перевірнику роботи; серед 4 404 канонічних класів до глибини 20 напряму доводиться перевіряти не більше одного числа (межа — 4 096).

### Запуск (`cmd/cal`, пакет `runner`)

```bash
go run ./cmd/cal -ticks 5000
```

- `-config файл.json` — конфігурація; у файлі досить указати лише змінені значення, решта береться за замовчуванням. Невідомі поля, зайві дані й некоректні значення відхиляються. `-print-config` виводить повну конфігурацію (зручно як шаблон).
- `-serve 127.0.0.1:порт` вмикає веб-спостерігач (див. нижче). `-ticks N`, `-seed S` перекривають значення з конфігурації; `-every N` — рядок прогресу кожні N тіків (0 — без прогресу); `-runs тека` — куди писати результати (за замовчуванням `runs`).
- Результати: `runs/<seed>-<UTC-час>/` (при збігу назви — суфікс `-2`, `-3`, …): `config.json` (фактична конфігурація), `ledger.jsonl` і `ledger.jsonl.head` (журнал відкриттів з якорем), `events.jsonl` (журнал подій), `metrics.jsonl` (стан процесу), `candidates.jsonl` (кандидати), `genomes.jsonl` (кожен різний геном запуску один раз: тік, хеш, довжина, код у hex; разом із подіями `death` — архів загиблих), `rewards.jsonl` (кожна оплачена відповідь на завдання: тік, організм, хеш геному, сімейство, рівень, параметри, відповідь, виплата; у `events.jsonl` ці події не пишуться), `branch.json` (лише в гілці, див. нижче), `run.json` (стан запуску: `running`, `frozen`, `stopped` або `archived`, тік, причина, тригери, звіт, знімок), `summary.json` (підсумок: причина зупинки, лічильники, родини, найбільше покоління, ніші). Тека `runs/` не потрапляє в Git.
- `metrics.jsonl` — рядок на тіку 0, кожні `metrics_every` тіків (за замовчуванням 100; 0 — лише тік 0, знімки й зупинка), на тіку кожного знімка і при зупинці: популяція, родини, найбільше покоління, живі засновники, іммігранти й організми, що подавали числа, енергія, рекорди, ніші, кандидати, найбільша бітова довжина, тіків від останнього рекорду; у `window` — що сталося з попереднього рядка (народження, загибелі, іммігранти, подання, нові числа, кандидати, рекорди, нагороди, витрати та їхні складові, енергія іммігрантів, загиблих і переповнення, невдалі народження, загибелі від віку; зміна `alive_energy` між рядками дорівнює `immigration + rewards + pool_paid − costs − dissipated − overflow`); `tasks` — лічильники сімейств від початку запуску (запити, видані екземпляри, правильні, неправильні, відомі, оплачені, виплата) з відкритим рівнем, у `window.tasks` — за вікно. Ряд показує перебіг запуску й тоді, коли рекордів немає.
- `candidates.jsonl` — нові непарні числа, стандартна траєкторія яких не опустилася нижче початкового числа за бюджет оцінювача: тік, число, бюджет, організм, хеш геному. Це не контрприклади, а числа для повторної перевірки з більшим бюджетом.
- `snapshots/` — знімки повного стану світу кожні `snapshot_every` тіків (за замовчуванням 10 000; 0 — лише при зупинці) і при зупинці: `tick-<тік>.json.gz` (JSON у gzip: конфігурація світу та її хеш, лічильники, стан генератора випадкових чисел, організми з геномами й пам'яттю, вільні місця, множини побачених чисел, відповідей і сертифікатів, рівні сімейств, хеш стану). Записи рекордів оцінювача відновлюються з `ledger.jsonl`. `snapshots/manifest.jsonl` — рядок на знімок: тік, причина (`schedule` або `stop`), файл і його SHA-256, хеш стану, хеш конфігурації запуску без `ticks`, тік останнього рядка `metrics.jsonl`, кількість записів журналу відкриттів і хеш останнього, розміри файлів запуску.
- `-resume тека` продовжує зупинений запуск з його останнього знімка ще на `-ticks N` тіків (за замовчуванням — `ticks` з `config.json` теки) і дописує нові рядки в ті самі файли; `summary.json` переписується. Продовження можливе, лише якщо журнал відкриттів і файли запуску точно такі, як записано в маніфесті для останнього знімка, `config.json` не змінено (крім `ticks` і `freeze`), а рядок метрик записано на тіку знімка (запуск зупинився штатно або аварійно завершився одразу після знімка; при зупинці з помилкою знімок не пишеться); інакше — лише гілка від знімка (`-branch`). Знімок перевіряється за SHA-256 і хешем стану; вимерлий запуск не продовжується. Разом із `-resume` не можна задавати `-config`, `-seed`, `-runs`, `-print-config`. Запуск T тіків, зупинка й продовження ще на T тіків дають ті самі записи журналу відкриттів (без часу запису `recorded_at` і хешів, що від нього залежать), події, кандидатів, геноми й виплати, що й запуск 2T тіків без зупинки; якщо T кратне `metrics_every` і `snapshot_every`, збігаються й `metrics.jsonl` та знімки, інакше в них з'являються рядки моменту зупинки.
- FREEZE (напівавтоматичний режим, `docs/ARCH.md` 36, 37.1): після тіку, на якому спрацював тригер, світ зупиняється, пише знімок (причина `freeze`), звіт `freeze-<тік>.json` і статус `frozen` у `run.json`; команда виводить тригери, шлях до звіту й можливі рішення. Тригери (розділ `freeze` конфігурації, 0 вимикає тригер): `every` — за розкладом (10 000 тіків); `population_percent` — загроза вимирання: популяція нижче 5 % місць (спрацьовує один раз, доки популяція не повернеться до порогу); `stagnation_ticks` — застій: 2 000 тіків без рекордів, сертифікатів P1, нових рівнів і виплат пулу; `dominance_percent`/`dominance_ticks` — одна родина має ≥ 90 % популяції протягом 1 000 тіків; `pool_use_percent`/`pool_ticks` — перекіс економіки: за вікно 1 000 тіків виплачено < 10 % пулу. Спрацьований тригер починає своє вікно заново; стан тригерів зберігається в маніфесті знімків, тож продовжений запуск зупиняється на тих самих тіках, що й незупинений. Звіт: тригери з поясненням, знімок і хеш стану, метрики з вікном від початку запуску (зокрема лічильники сімейств завдань), до 10 провідних родин (організми, частка, енергія, покоління, рекорди, зароблене), економіка (пул запропонований і виплачений, частка, нагороди, витрати, енергія). Рішення людини: `-resume тека` — продовжити; `-archive-run тека` — архів (статус `archived`, `-resume` після цього відмовляє; запуск, який ще триває, перепише статус при зупинці, тож архівувати лише зупинений); `-branch` — гілка зі зміненими правилами (нижче). Запуски на значеннях за замовчуванням (seed 1–3) зупиняються через загрозу вимирання на тіках 610–642; продовжений seed 1 — через перекіс економіки на тіку 1000 (пул не використано).
- Зупинка: усі тіки, FREEZE, вимирання популяції або Ctrl+C (після поточного тіку, підсумок записується; другий Ctrl+C завершує процес одразу).
- Гілки (`docs/ARCH.md` 37): `cal -branch <тека>/snapshots/tick-<тік>.json.gz [-config зміни.json] [-reason текст] [-ticks N] [-runs тека]` створює нову теку `<батько>-b<тік>-<UTC-час>` від будь-якого знімка запуску (не лише останнього). `-config` містить лише змінені значення поверх `config.json` батька; `-ticks` — тривалість гілки (за замовчуванням `ticks` батька). У гілку копіюються журнал відкриттів і файли запуску батька до моменту знімка та сам знімок; батьківська тека лише читається. `branch.json`: абсолютний шлях батька, знімок, його SHA-256 і хеш стану, тік, причина, зміни конфігурації за JSON-шляхами (старе й нове значення; `ticks` не вважається зміною), час створення. Правила світу змінюються між тіками: `slots`, `vm.mem_size`, `seen_capacity` і `tasks.answered_capacity` мають лишитися, живі геноми й пам'ять мають відповідати новим межам, відкриті рівні — не більші за `tasks.max_level`; сімейство з вагою, що стала додатною, відкриває рівень 1, з вагою 0 — закривається. Гілка — звичайний запуск: її можна продовжити, заморозити й розгалузити далі. Контрольна гілка без змін повторює решту історії батька: ті самі знімки й файли запуску, записи журналу відкриттів — без часу запису `recorded_at` і хешів, що від нього залежать. Тека гілки не може бути всередині теки батька. Якщо гілку не вдалося почати (несумісні зміни, знімок не з маніфесту, файли батька коротші), її тека видаляється. Разом із `-branch` не можна задавати `-seed`, `-resume`, `-print-config`; `-reason` — лише з `-branch`.
- Коди виходу: 0 — виконано, 1 — помилка запуску, 2 — некоректні прапорці чи конфігурація, запуск, який не можна продовжити з його останнього знімка (немає знімків, знімок пошкоджений, файли чи конфігурацію змінено після нього), або гілка, яку не можна почати, 130 — перервано.
- Конфігурація має розділи `ticks`, `metrics_every`, `snapshot_every`, `freeze`, `world` (параметри `ecosystem`, зокрема `vm`, `vm_costs`, `genome`) і `evaluator`. Окрім окремих меж, обмежено пам'ять повної популяції: `slots×max_len ≤ 2^25`, `slots×mem_size ≤ 2^22`, `slots×mem_size×max_bits ≤ 2^33`; ціна народження не більша за `reproduce_threshold − 2`.

### Веб-спостерігач (пакет `visualizer`)

```bash
go run ./cmd/cal -serve 127.0.0.1:8080 -ticks 5000
```

Сторінка `http://127.0.0.1:8080/` показує світ під час запуску; після завершення — фінальний стан, доки не натиснути Ctrl+C; після FREEZE рядок стану показує FROZEN, тік, тригери й можливі рішення. Між тіками за замовчуванням 100 мс (`-tick-delay`, наприклад `-tick-delay 0`).

- Поле — проєкція місць популяції (місце s — стовпець s mod ширина, рядок s div ширина; ширина — найменший квадрат, що вміщує всі місця; зайві клітинки останнього рядка не малюються). Клітинка з рамкою — організм, колір — родина (засновник), яскравість — енергія відносно порога розмноження. Клік або стрілки й Enter вибирають клітинку; праворуч — деталі організму й код геному, крапкою позначено його родину.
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
| `ecosystem/` | Світ: місця популяції, двофазний тік, енергія й витрати, розмноження, завдання й пул, рівні, іммігранти для тестів, журнал подій, знімок і відновлення стану, зміна правил для гілки, тести |
| `tasks/` | Сімейства завдань v1: генератори екземплярів і перевірники (C1, C5, S1, S2, S3, R2, P1), потік екземплярів, тести |
| `runner/` | Конфігурація JSON, запуск світу з записом результатів, знімки й продовження запуску, FREEZE і тригери, гілки, тести |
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

Phase 0 (mathematical core and discovery ledger) and phase 1 (first living world: organism virtual machine, genomes with mutations, trusted evaluator, ecosystem, headless runner `cmd/cal` and web observer) are done. Phase 2 (evolution and progress measurement): the process metrics series and the candidate list are ready; the rest of the phase is suspended. Phase 3 moves to the CAL v1 architecture: [docs/ARCH.md](docs/ARCH.md) (architecture) and [docs/TRY.md](docs/TRY.md) (initial research directions and founder algorithms), both in Ukrainian; the laws of the first version are agreed; population slots, the two-phase tick, the life cycle and the economy are implemented (item 8.8), as are the task infrastructure and the families C1, S1, S3 (item 8.9.1) and C5, S2, R2 (item 8.9.2) and P1 (item 8.9.3), as are state snapshots and resuming a run (item 8.10.1) and FREEZE with the semi-automatic mode (item 8.10.2) and experiment branches (item 8.10.3). The original concept behind phases 0–2 is [HANDOFF.md](HANDOFF.md) (historical, Ukrainian); the work plan is [TODO.md](TODO.md) (Ukrainian).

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

- `Run(prog, limits, costs, state, rng)` executes a program once and returns the halt reason, steps, fuel used, submitted numbers (`SUBMIT`) and registers. `RunEnv(…, env)` adds the world through the `Env` interface: the instructions `TASK` (request a task), `ANSWER` (answer it), `ENERGY` (own energy at the start of the tick) and `LEVEL` (open level of a family); request and verification prices are paid from the fuel.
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

Mutation kinds: `point` (opcode), `operand` (register), `constant` (step ±1..8 or a new value), `insert`, `delete`, `duplicate` (segment up to `MaxDupLen`). A kind is drawn in proportion to its weight among the applicable ones (no insert or duplicate at `MaxLen`, no delete at `MinLen`). The number of mutations of a child is Poisson with mean `MutationRate` (default 1, at most `MaxMutations`), so about 37 % of children are exact copies. Default weights: `point`, `operand`, `constant`, `delete` 0.2 each, `insert` 0.12, `duplicate` 0.08 (growth and shrinking of the length are balanced). Defaults are in `DefaultConfig`.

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

The CAL world (`docs/ARCH.md` 12.6, 14.5, 17.1, 28.0): a population of at most `slots` places. A slot is only a number in the population: it has no geometry and does not affect life (the observer's field is a projection of slot numbers).

- `New(cfg, evaluator, events)` places `InitialPopulation` random founders on random slots. `Step()` runs one tick; `Stats()`, `Organisms()`, `At(slot)` and `StateHash()` expose the world state.
- A tick has two phases. *Execution*: every organism alive at the start of the tick pays upkeep (`upkeep` + `genome_upkeep` × genome length + `memory_upkeep` per 64 bits of persistent memory, in proportion to the bits) and runs its genome in the VM (fuel at most its energy); a run depends only on the organism's own state, so the order of runs does not affect the result. *Commit*, in ID order: the task pool of the tick is shared among the correct answers (see below); the `evaluator` judges the submitted numbers while the organism has energy (the submitter pays for evaluation; an equal record goes to the smaller ID); then deaths (energy 0 or age `max_age`); then births; finally energy above `energy_cap` × `reproduce_threshold` dissipates.
- Birth: at energy ≥ `reproduce_threshold` the parent pays `birth_cost` + `copy_cost` × genome length, the child gets the `child_share` of the rest and appears on a random free slot. Without a free slot there is no birth, the parent pays nothing and the event is counted in `failed_births`. The child's mutations depend only on the world seed, the parent's ID and the birth number.
- Immigrants are for tests only: when the population at the end of a tick is below `MinPopulation`, new random founders with `InitialEnergy` are placed on random free slots (default 0 — disabled; new organisms appear only by birth).
- Tasks (`docs/ARCH.md` 22.7, package `tasks`): an organism requests an instance of a family and level with `TASK` (price `request_price`, at most `max_tasks` requests per run, refused ones included) and answers with `ANSWER` (price: the family's `verify_price` × level). Correctness is checked at once. Only a new instance earns: a correct answer to an instance already paid in this run gets the code "known" and is not paid (the world remembers the last `answered_capacity` paid instances and forgets the oldest); when several organisms solve the same new instance in one tick, the smallest ID gets it. In the commit phase the `pool` is split among the families by `family_weights`, and within a family among the new correct answers in proportion to their levels, at most `reward_cap` × level per answer; what is not paid does not carry over. P1 is paid not from the pool but a fixed `certificate_reward` for every new certified class (a discovery reward, like records); the P1 weight only enables the family. The world keeps certified classes without forgetting. Level l means numbers of 8·l bits; level 1 is open at the start, and the next opens when, within `level_window` ticks, the share of correct answers among at least `level_min_attempts` answers at the highest open level exceeds `level_up_percent` (up to `max_level`). Family counters are in `Stats.Tasks`; events `reward` (every paid answer) and `level` (a level opened).
- Energy never goes negative and the balance is exact: alive energy = initial + immigrants + discovery rewards (records and P1 certificates) + pool payments − costs − energy of the dead − overflow; costs = compute + upkeep + memory + verification + requests + reproduction (separate counters in `Stats`).
- The same configuration, seed and evaluator state give the same sequence of states; `StateHash` is a SHA-256 of the world state without the evaluator records (they are rebuilt from the discovery ledger).
- JSON Lines event log (`NewJSONLSink`), separate from the discovery ledger: `found`, `immigrate`, `birth` (with the list of mutations; empty for an exact copy), `death` (cause `energy` or `age` and the life summary `life`: birth tick, records, submissions, energy earned, children), `record` (reference to the discovery ledger record), `candidate` (a new number that did not descend within the evaluator budget; field `number`). Every lineage leads to a founder or an immigrant.
- Process counters in `Stats`: submissions (`submissions`), new odd numbers (`new_numbers`), candidates (`candidates`), the largest bit length of a submitted odd number, the tick of the last record, failed births, deaths by age. "New" means not among the `seen_capacity` most recent distinct submitted numbers. The oldest are forgotten, so a number submitted again after eviction counts as new (and a candidate may repeat). 64-bit hashes are stored: a new number is wrongly taken as seen with probability of order N·k/2^64 per run (k — capacity, N — number of new numbers; ≈6·10^-5 for k = 2^20, N = 2^30). Each organism has its submission count (`Submitted`), energy earned (`Earned`), number of children (`Children`) and an immigrant flag (`Immigrant`).

| Parameter | Default |
|---|---|
| `slots` | 1,024 |
| `initial_population` | 256 |
| `min_population` | 0 (no immigrants) |
| `initial_energy` | 50,000 |
| `upkeep` | 50 per tick |
| `genome_upkeep` | 1 per instruction per tick |
| `memory_upkeep` | 1 per 64 bits per tick |
| `reproduce_threshold` | 100,000 |
| `birth_cost` + `copy_cost` | 1,000 + 10 per instruction |
| `child_share` | 0.5 |
| `energy_cap` | 4 reproduction thresholds |
| `max_age` | 1,000 ticks |
| `seen_capacity` | 1,048,576 numbers (at most 2^22) |
| `vm` | fuel 10,000, steps 10,000, 4,096 bits, 4 submissions, 8 memory cells |
| `tasks` | pool 50,000 per tick; weights C1, C5, S1, S2, S3, R2, P1 of 1 each (P1 takes no pool share); a P1 certificate earns 5,000; request 20; verification 5 × level for every family; `reward_cap` 5,000 × level; 4 tasks per run; levels up to 64; window 100 ticks, 50 answers, over 50 %; memory of 2^20 paid instances |

The economic values are starting points for calibration. Runs with the defaults (seeds 1, 2, 3): the population of random founders dies out between ticks 1000 and 1181; not one correct task answer, no pool payments, the only income is records. A world of two hand-written C1 founders (test `TestSolversLiveOnThePool`) lives on the pool for 300 ticks, has descendants and opens C1 levels. Founder algorithms are item 8.13.

The previous model (toroidal field with immigrants, before item 8.8): in 5000-tick runs the population stayed at 64 mostly through immigrants, and new records stopped by about tick 1000.

### Package `tasks`

Registry of the CAL v1 task families (`docs/ARCH.md` 22.7): kernel code that generates instances and checks answers; organisms never see it. Level l means numbers of 8·l bits. An instance comes from a stream that depends only on the world seed, the family, the level, the organism, the tick and the request number, so it does not depend on the order of runs.

| ID | Family | Parameters | Answer |
|---|---|---|---|
| 1 | C1 | odd n | σ(n) = min{k ≥ 1 : C^k(n) < n} |
| 2 | C5 | odd n ≡ 1 mod 4 (r(n) = 1) | block (a, q, w): a = v₂(3n+1), z = T(n), z+1 = 2^q·u with odd u, w = 2·3^(q−1)·u − 1, the next odd state with r = 1 (`collatz.Block`) |
| 3 | S1 | n, k = 8·l | parity vector of n for k steps of the Terras map (x/2 or (3x+1)/2): bit i is the parity of T^i(n) |
| 4 | S2 | c, k = 8·l (0 ≤ c < 2^k) | (o, b): T^k(n) = (3^o·n + b)/2^k for all n ≡ c mod 2^k (T is the Terras map, o the number of odd steps) |
| 5 | S3 | m | odd x with (3x+1)/2 = m (exists only if m ≡ 2 mod 3), otherwise 0 |
| 6 | R2 | base (b = 8·l bits, lower half zero), τ(b) = 3b | odd n with the upper half of base (base ≤ n < base + 2^(b/2)) and σ(n) ≥ τ(b); the organism chooses the lower half |
| 7 | P1 | largest depth 8·l | descent certificate (c, m, j, v, N) of the class c mod 2^m: v is the parity vector of c for j Terras steps with o ones, 3^o < 2^j, N = ⌊b/(2^j − 3^o)⌋ + 1 (the smallest threshold; b from the S2 formula), every n of the class with 1 < n < N descends (checked directly) |

The threshold τ(b) = 3b comes from measurements: 5 of the 8 possible upper halves of 8-bit numbers, 118 of 128 at 16 bits and all at 24 bits admit a solution; a random odd lower half reaches it with probability 9 %, 2.4 % and 1 %. At 64, 128 and 256 bits a search among lower halves with a long tail of ones solved all 40 tested instances, while all ones alone fails for about half of them. A shared task "any new number" was rejected: numbers with a long tail of ones pass the threshold whatever their upper bits, so a counter would earn without search. C5 and S2 answers at high levels may be longer than `vm.max_bits`; such instances cannot be solved. P1 accepts only the canonical form of a certificate: m = j, and j is the first step with 3^o < 2^j. A subclass c mod 2^m with m > j has the same certificate as its ancestor c mod 2^j, and without this rule one class would earn 2^(m−j) rewards; canonical classes are disjoint and finitely many at each depth: 1, 1, 0, 1, 2, 0, 3, 7, 0, 12, 0, 30 for j = 1…12, and those up to depth 8 leave 19 of the 128 odd classes mod 2^8 without a certificate (14.8 %, `docs/TRY.md` section 4). The threshold is canonical too, the smallest possible, since a larger one would only add work for the checker; among the 4,404 canonical classes up to depth 20 at most one number needs a direct check (the limit is 4,096).

### Running (`cmd/cal`, package `runner`)

```bash
go run ./cmd/cal -ticks 5000
```

- `-config file.json` — configuration; the file only needs the values it changes, the rest are defaults. Unknown fields, trailing data and invalid values are rejected. `-print-config` prints the full configuration (useful as a template).
- `-serve 127.0.0.1:port` enables the web observer (see below). `-ticks N` and `-seed S` override the configuration; `-every N` prints a progress line every N ticks (0 — none); `-runs dir` sets where results go (default `runs`).
- Results: `runs/<seed>-<UTC time>/` (with a suffix `-2`, `-3`, … if the name exists): `config.json` (effective configuration), `ledger.jsonl` and `ledger.jsonl.head` (discovery ledger with its anchor), `events.jsonl` (event log), `metrics.jsonl` (process state), `candidates.jsonl` (candidates), `genomes.jsonl` (every distinct genome of the run once: tick, hash, length, hex code; together with `death` events — the archive of the dead), `rewards.jsonl` (every paid task answer: tick, organism, genome hash, family, level, parameters, answer, payment; these events are not written to `events.jsonl`), `branch.json` (only in a branch, see below), `run.json` (state of the run: `running`, `frozen`, `stopped` or `archived`, tick, reason, triggers, report, snapshot), `summary.json` (summary: stop reason, counters, families, highest generation, niches). The `runs/` directory is not tracked by Git.
- `metrics.jsonl` — a line at tick 0, every `metrics_every` ticks (default 100; 0 — only tick 0, snapshots and the stop), at the tick of every snapshot and at the stop: population, families, highest generation, living founders, immigrants and organisms that have submitted numbers, energy, records, niches, candidates, largest bit length, ticks since the last record; `window` holds what happened since the previous line (births, deaths, immigrants, submissions, new numbers, candidates, records, rewards, costs and their components, energy of immigrants, of the dead and of the overflow, failed births, deaths by age; the change of `alive_energy` between lines equals `immigration + rewards + pool_paid − costs − dissipated − overflow`); `tasks` holds the family counters since the start (requests, issued instances, correct, wrong, known, paid answers, payment) with the open level, `window.tasks` those of the window. The series shows the course of a run also when there are no records.
- `candidates.jsonl` — new odd numbers whose standard trajectory did not go below the starting number within the evaluator budget: tick, number, budget, organism, genome hash. These are not counterexamples but numbers for a recheck with a larger budget.
- `snapshots/` — snapshots of the full world state every `snapshot_every` ticks (default 10,000; 0 — only at the stop) and at the stop: `tick-<tick>.json.gz` (gzipped JSON: the world configuration and its hash, counters, the random generator state, organisms with genomes and memory, free slots, the sets of seen numbers, answers and certificates, family levels, the state hash). The evaluator's records are rebuilt from `ledger.jsonl`. `snapshots/manifest.jsonl` has a line per snapshot: tick, reason (`schedule` or `stop`), file and its SHA-256, state hash, hash of the run configuration without `ticks`, tick of the last `metrics.jsonl` line, number of discovery ledger records and the hash of the last one, sizes of the run files.
- `-resume dir` continues a stopped run from its last snapshot for `-ticks N` more ticks (default: `ticks` of the directory's `config.json`) and appends new lines to the same files; `summary.json` is rewritten. A run can be resumed only if the discovery ledger and the run files are exactly as the manifest records them for the last snapshot, `config.json` is unchanged (except `ticks` and `freeze`) and a metrics line was written at the snapshot tick (the run stopped normally, or crashed right after the snapshot; a run stopped by an error writes no snapshot); otherwise only a branch from a snapshot is possible (`-branch`). The snapshot is checked against its SHA-256 and the state hash; an extinct run is not resumed. `-config`, `-seed`, `-runs` and `-print-config` cannot be combined with `-resume`. A run of T ticks, a stop and a resume for T more ticks give the same discovery ledger records (apart from the time `recorded_at` and the hashes that depend on it), events, candidates, genomes and payments as a run of 2T ticks without a stop; if T is a multiple of `metrics_every` and `snapshot_every`, `metrics.jsonl` and the snapshots are equal too, otherwise they gain lines for the moment of the stop.
- FREEZE (semi-automatic mode, `docs/ARCH.md` 36, 37.1): after the tick on which a trigger fired the world stops and writes a snapshot (reason `freeze`), the report `freeze-<tick>.json` and the status `frozen` in `run.json`; the command prints the triggers, the report path and the possible decisions. Triggers (section `freeze` of the configuration, 0 turns a trigger off): `every` — on a schedule (10,000 ticks); `population_percent` — threat of extinction: the population is below 5 % of the slots (fires once until the population is back at the threshold); `stagnation_ticks` — stagnation: 2,000 ticks without records, P1 certificates, new levels and pool payments; `dominance_percent`/`dominance_ticks` — one family holds ≥ 90 % of the population for 1,000 ticks; `pool_use_percent`/`pool_ticks` — economic skew: less than 10 % of the pool paid in a window of 1,000 ticks. A fired trigger starts its window anew; the trigger state is stored in the snapshot manifest, so a resumed run stops at the same ticks as one that did not stop. Report: triggers with an explanation, snapshot and state hash, metrics with the window from the start of the run (including the task family counters), up to 10 leading families (organisms, share, energy, generation, records, earnings), economy (pool offered and paid, share, rewards, costs, energy). The decision of a person: `-resume dir` — continue; `-archive-run dir` — archive (status `archived`, `-resume` refuses it afterwards; a run that is still going on overwrites the status when it stops, so archive only a stopped run); `-branch` — a branch with changed rules (below). Runs with the defaults (seeds 1–3) stop on the threat of extinction at ticks 610–642; seed 1 resumed stops on the economic skew at tick 1000 (the pool is unused).
- Stopping: all ticks done, FREEZE, the population died out, or Ctrl+C (after the current tick, the summary is written; a second Ctrl+C terminates at once).
- Branches (`docs/ARCH.md` 37): `cal -branch <dir>/snapshots/tick-<tick>.json.gz [-config changes.json] [-reason text] [-ticks N] [-runs dir]` creates a new directory `<parent>-b<tick>-<UTC time>` from any snapshot of a run (not only the last). `-config` holds only the changed values over the parent's `config.json`; `-ticks` is the length of the branch (default: the parent's `ticks`). The branch gets the parent's discovery ledger and run files up to the snapshot and the snapshot itself; the parent directory is only read. `branch.json`: absolute path of the parent, snapshot, its SHA-256 and state hash, tick, reason, configuration changes by JSON path (old and new value; `ticks` is not a change), creation time. The world rules change between ticks: `slots`, `vm.mem_size`, `seen_capacity` and `tasks.answered_capacity` must stay, the living genomes and memory must fit the new limits, open levels must not exceed `tasks.max_level`; a family whose weight becomes positive opens level 1, one whose weight becomes 0 is closed. A branch is an ordinary run: it can be resumed, frozen and branched again. A control branch without changes repeats the rest of the parent's history: the same snapshots and run files, and discovery ledger records apart from the time `recorded_at` and the hashes that depend on it. The branch directory cannot be inside the parent directory. If a branch cannot start (incompatible changes, a snapshot not in the manifest, parent files too short), its directory is removed. `-seed`, `-resume` and `-print-config` cannot be combined with `-branch`; `-reason` only with `-branch`.
- Exit codes: 0 — done, 1 — run failed, 2 — bad flags or configuration, a run that cannot be resumed from its last snapshot (no snapshots, a damaged snapshot, files or configuration changed after it), or a branch that cannot start, 130 — interrupted.
- The configuration has the sections `ticks`, `metrics_every`, `snapshot_every`, `freeze`, `world` (`ecosystem` parameters, including `vm`, `vm_costs`, `genome`) and `evaluator`. Besides the individual limits, the memory of a full population is bounded: `slots×max_len ≤ 2^25`, `slots×mem_size ≤ 2^22`, `slots×mem_size×max_bits ≤ 2^33`; the price of a birth is at most `reproduce_threshold − 2`.

### Web observer (package `visualizer`)

```bash
go run ./cmd/cal -serve 127.0.0.1:8080 -ticks 5000
```

The page `http://127.0.0.1:8080/` shows the world while it runs; after the run it shows the final state until Ctrl+C; after a FREEZE the status line shows FROZEN, the tick, the triggers and the possible decisions. The pause between ticks is 100 ms by default (`-tick-delay`, e.g. `-tick-delay 0`).

- The field is a projection of the population slots (slot s is column s mod width, row s div width; the width is the smallest square that holds all slots; unused cells of the last row are not drawn). An outlined cell is an organism, its colour is the family (founder), its brightness the energy relative to the reproduction threshold. Click, or arrow keys and Enter, select a cell; the detail panel shows the organism and its genome code, and a dot marks its family.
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
| `ecosystem/` | World: population slots, two-phase tick, energy and costs, reproduction, tasks and pool, levels, test immigrants, event log, state snapshot and restore, rule changes for a branch, tests |
| `tasks/` | Task families v1: instance generators and checkers (C1, C5, S1, S2, S3, R2, P1), instance stream, tests |
| `runner/` | JSON configuration, running the world with result files, snapshots and resuming a run, FREEZE and triggers, branches, tests |
| `cmd/cal/` | Run command (headless or with the web observer), tests |
| `visualizer/` | Web observer: server, API, SSE, page (`static/`), tests |
| `docs/vm.md` | VM instructions, costs and limits |
| `HANDOFF.md` | Original concept of phases 0–2 (historical) |
| `docs/ARCH.md` | CAL v1 architecture: agreed principles and proposals |
| `docs/TRY.md` | Initial research directions, hypotheses and founder algorithms |
| `TODO.md` | Work items and their history |
| `go.mod` | Go module `github.com/andysu/collatz-game` |
