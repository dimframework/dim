# Changelog

All notable changes to this project will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.0.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

---

## [v0.17.0] - 2026-11-29

### Changed
- **BREAKING: `TokenStore` mendapat method `RevokeSession(ctx, userID, sessionID, tokenHash)`.** Implementasi `TokenStore` milik aplikasi harus menambahkannya. `DatabaseTokenStore` dan `MockTokenStore` sudah mengimplementasikannya. `AuthService.Logout` kini memakainya, bukan `RevokeRefreshToken`.
- **`RefreshToken.SessionID`** menyimpan claim `sid` refresh token. `Login` dan `RefreshToken` mengisinya, dan token hasil rotasi mewarisi `sid` pendahulunya, sehingga satu sesi menjadi satu garis token. Field ini tidak ikut diserialisasi ke JSON.
- **Migrasi bawaan versi 7 (`add_refresh_tokens_session_id`)** menambah kolom `session_id` ke `refresh_tokens`, dan ikut terdaftar di `GetTokenMigrations`. Baris lama bernilai `NULL`. Jalankan `migrate` sesudah memperbarui, karena `SaveRefreshToken` menulis kolom ini. Versi 7 bertabrakan dengan migrasi aplikasi yang memakai versi integer `7`, sama seperti versi 6.

### Fixed
- **Logout yang berlomba dengan refresh tidak lagi meninggalkan refresh token baru yang hidup.** Closes [#35](https://github.com/dimframework/dim/issues/35).
  - Sebelumnya `Logout` hanya mencabut token yang dipegang klien, tanpa kunci `users`. Bila refresh atas sesi yang sama commit lebih dulu, logout mengenai token lama yang sudah dirotasi dan token barunya tetap hidup.
  - `RevokeSession` mengikuti kontrak pencabut dari #33: di PostgreSQL, baris `users` dikunci `FOR NO KEY UPDATE`, lalu semua token aktif milik User itu dengan `session_id` yang sama (atau `token_hash` yang dipegang klien) dicabut di transaksi yang sama. Logout yang menang lebih dulu membuat rotasi menunggu lalu gagal dengan 401. Rotasi yang menang lebih dulu membuat logout menunggu, lalu token barunya ikut dicabut.
  - **Dampak perilaku**: logout hanya mencabut sesi itu. Sesi lain milik User yang sama, di perangkat lain, tidak tersentuh. Logout dengan refresh token yang sudah dirotasi kini ikut mencabut token turunannya. Sebelumnya logout seperti itu tidak berefek pada sesi yang masih hidup.
  - Token yang tersimpan sebelum migrasi versi 7 tidak punya `session_id`. Logout dengan token seperti itu tetap mencabutnya lewat hash-nya, dan token turunannya yang lahir sesudah pembaruan ikut tercabut lewat claim `sid`.

---

## [v0.16.0] - 2026-11-29

### Changed
- **BREAKING: `TokenStore` mendapat dua method baru**, `RotateRefreshToken(ctx, oldTokenHash, newToken)` dan `ResetPassword(ctx, resetTokenHash, passwordHash)`. Implementasi `TokenStore` milik aplikasi harus menambahkan keduanya. `DatabaseTokenStore` dan `MockTokenStore` sudah mengimplementasikannya. Sentinel `ErrRefreshTokenNotActive` dan `ErrPasswordResetTokenNotActive` menandai token yang tidak aktif.
- **`AuthService.ResetPassword` tidak lagi memanggil `AuthUserStore.FindByID` dan `AuthUserStore.Update`.** Password diganti oleh `TokenStore.ResetPassword` di transaksi yang sama dengan pencabutan token. `DatabaseTokenStore` menulis kolom `users.password`; aplikasi yang menyimpan password di tempat lain perlu `TokenStore` sendiri.

### Fixed
- **Rotasi refresh token kini atomik.** Closes [#33](https://github.com/dimframework/dim/issues/33).
  - Sebelumnya `AuthService.RefreshToken` membaca token, mencabutnya dengan galat yang diabaikan, lalu menyimpan token baru, tanpa transaksi. Dua refresh serentak dengan token yang sama sama-sama lolos dan melahirkan dua sesi hidup.
  - `RotateRefreshToken` mencabut token lama lewat compare-and-set (`UPDATE … WHERE token_hash = $2 AND user_id = $3 AND revoked_at IS NULL AND expires_at > $4 RETURNING id`) dan menyimpan token baru di transaksi yang sama. Nol baris berarti 401 tanpa token baru. Galat pencabutan tidak lagi diabaikan.
- **Pencabutan massal tidak lagi tertinggal oleh rotasi yang sedang berjalan.** Pencabutan bisa jatuh di antara pembacaan dan penyimpanan milik refresh, sehingga token baru tersimpan sesudah pencabutan dan sesinya bertahan, termasuk sesudah `ResetPassword` bawaan.
  - Di PostgreSQL, rotasi mengunci baris `users` pemilik dengan `FOR SHARE` sebelum compare-and-set. `RevokeAllUserTokens` kini mengunci baris itu dengan `FOR NO KEY UPDATE` dalam satu transaksi sebelum mencabut.
  - `ResetPassword` bawaan kini satu transaksi: token reset ditandai terpakai lewat compare-and-set (sekaligus mencegah token reset dipakai dua kali secara serentak), `UPDATE users` mengganti password dan mengunci barisnya, lalu semua refresh token dicabut.
  - **Syarat bagi pencabut milik aplikasi**: kunci baris `users` pemilik dengan `FOR UPDATE` atau `FOR NO KEY UPDATE` (misalnya `UPDATE users … WHERE id = $1`), lalu cabut token di transaksi yang sama. `UPDATE refresh_tokens SET revoked_at = … WHERE user_id = $1` tanpa kunci itu masih bisa meninggalkan token hidup. Kontraknya tertulis di dokumentasi `TokenStore`.
  - SQLite tidak punya penguncian baris. Kebenarannya bertumpu pada SQLite yang hanya mengizinkan satu penulis sekaligus; transaksi rotasi dan reset diawali `UPDATE`.

---

## [v0.15.0] - 2026-10-23

### Added
- **`GetRoutePattern(r)` / `Ctx.RoutePattern()`**: Mengembalikan pola rute yang cocok persis seperti saat didaftarkan, termasuk prefix `Group` — `/users/{id}` untuk request ke `/users/42`, `/health` untuk rute statis, `/files/{path...}` untuk catch-all. String kosong bila tidak ada rute yang melayani request (404, 405, redirect trailing slash, `Static`/`SPA`). Closes [#26](https://github.com/dimframework/dim/issues/26).
  - Sebelumnya router membuang polanya setelah membangun pohon, sehingga label metrik per-rute dan pencatatan rute yang membawa rahasia di path-nya (`/reset/{token}`) hanya bisa dikerjakan dengan menjahit ulang polanya sebagai closure di tiap pendaftaran — duplikasi yang dapat berbeda dari pola sebenarnya tanpa satu pun galat.
  - **Terbaca dari middleware global setelah `next` kembali.** Middleware metrik dan access log biasanya dipasang lewat `router.Use` dan menulis sesudah handler selesai, di luar dispatch router. Nilai yang dipasang ke context saat dispatch tidak akan pernah terlihat di sana, jadi router kini memasang satu wadah per request *sebelum* middleware global berjalan, lalu mengisinya saat rute ditemukan.
  - Rute statis (peta O(1)) dan rute pohon sama-sama mengisi polanya; rute statis selama ini tidak menulis apa pun ke context.
  - **Biaya per request**: wadah itu menuntut satu `r.WithContext` per request. Rute statis yang sebelumnya 0 alokasi kini 3 alokasi (~33 ns → ~420 ns pada `BenchmarkAfter_StaticRoute`). Rute berparameter turun dari 5 ke 3 alokasi, karena buffer parameternya kini menumpang di wadah yang sama — waktunya tidak berubah berarti.
  - Perilaku `GetParam` tidak berubah, termasuk pada router dim yang dipasang di dalam router dim lain: router terdalam yang menangkap parameter yang menjawab.

### Fixed
- **Kolom waktu tabel bawaan kini `TIMESTAMPTZ` di PostgreSQL**: 11 kolom di `users`, `refresh_tokens`, `password_reset_tokens`, `token_blocklist`, `rate_limits`, dan `applied_at` tabel pencatat migrasi sebelumnya `TIMESTAMP` tanpa zona, sehingga kebenarannya bergantung pada zona sesi database. Closes [#27](https://github.com/dimframework/dim/issues/27).
  - pgx membuang zona `time.Time` saat menulis ke kolom tanpa zona, dan `expires_at > NOW()` menafsirkan jam dinding UTC yang tersimpan di zona sesi. Pada sesi selain UTC, `DatabaseBlocklist.IsRevoked` menganggap token kedaluwarsa lebih awal sebesar offset sesi — pada `Asia/Jakarta`, token yang dicabut dengan sisa umur di bawah 7 jam **langsung diterima lagi**. Aplikasi selama ini harus memasang `RuntimeParams["timezone"] = "UTC"` agar aman.
  - **Migrasi bawaan versi 6 (`convert_timestamps_to_timestamptz`)** mengonversi database yang sudah ada dengan `ALTER COLUMN … TYPE timestamptz USING col AT TIME ZONE 'UTC'`, yang mempertahankan instannya. Hanya kolom yang masih `TIMESTAMP` yang disentuh, jadi migrasinya tidak berefek pada database baru dan aman dijalankan ulang; tabel yang tidak ada dilewati; semua tabel dikonversi dalam satu transaksi. `Down` mengembalikannya ke jam dinding UTC. Tidak berefek di SQLite.
  - `applied_at` dikonversi oleh `RunMigrationsIn` saat memastikan tabel pencatatnya ada, bukan oleh migrasi versi 6: migrasi tidak tahu di tabel pencatat mana ia dicatat, dan `RunMigrationsIn` mengizinkan banyak. `DatabaseBlocklist.InitSchema` dan `DatabaseRateLimitStore.InitSchema` / `GCRARateLimitStore.InitSchema` ikut mengonversi tabelnya, bagi aplikasi yang memakainya alih-alih migrasi.
  - **`GCRARateLimitStore` tidak lagi meng-cast placeholder waktunya ke `::timestamp`**. Atas kolom `TIMESTAMPTZ`, cast itu ditafsirkan di zona sesi, sehingga pada sesi selain UTC semua request sesudah yang pertama ditolak. Tanpa cast, tipenya mengikuti kolom — benar atas `TIMESTAMPTZ` maupun `TIMESTAMP` lama, di protokol extended maupun simple.
  - `DatabaseTokenStore` mengembalikan waktu dalam UTC seperti sebelumnya. pgx memindai `TIMESTAMPTZ` ke `time.Local`; tanpa normalisasi, JSON `RefreshToken`/`PasswordResetToken` akan bersufiks offset mesin.
  - **Perlu diperhatikan saat memperbarui:**
    - Jalankan `migrate` (atau `RunMigrations`) sesudah memperbarui. Sebelum migrasi versi 6 berjalan, kolomnya masih `TIMESTAMP` dan perilakunya sama seperti v0.14.0.
    - Sesudah konversi, `RuntimeParams["timezone"] = "UTC"` tidak lagi diperlukan demi kebenaran tabel bawaan dim. Kalau aplikasi memasangnya hanya karena alasan itu, pengaturannya boleh dicabut. Kalau kolom `TIMESTAMP` milik aplikasi sendiri masih bergantung padanya, pertahankan.
    - Konversinya mengasumsikan nilai lama adalah jam dinding UTC, yang benar untuk semua yang ditulis store dim. Nilai yang berasal dari `DEFAULT NOW()` — `users.created_at`/`updated_at` bila aplikasi tidak mengisinya sendiri, dan `migrations.applied_at` — tersimpan sebagai jam dinding **zona sesi saat ditulis**; bila sesi itu bukan UTC, nilainya bergeser sebesar offset-nya dan perlu dikoreksi manual.
    - `ALTER COLUMN … TYPE` menulis ulang tabelnya di bawah `ACCESS EXCLUSIVE` lock. Pada tabel `users` yang besar, jalankan migrasinya di luar jam sibuk.
    - PostgreSQL menolak mengubah tipe kolom yang dipakai view atau rule. Bila aplikasi punya view atas kolom-kolom di atas, migrasi versi 6 gagal sampai view-nya di-drop dan dibuat ulang.
    - Versi 6 bertabrakan dengan migrasi aplikasi yang memakai versi integer `6` (bukan timestamp `YYYYMMDDHHMMSS`): versi yang sudah tercatat dianggap sudah dijalankan, sehingga konversinya terlewat tanpa suara.
    - Aplikasi yang memindai kolom-kolom ini sendiri akan menerima `time.Local`, bukan UTC. Instannya sama; normalkan dengan `.UTC()` bila keluarannya diserialisasi.

---

## [v0.14.0] - 2026-10-13

### Added
- **`RateLimitConfig.Name`**: Memisahkan ember satu limiter dari limiter lain yang memakai store yang sama. Kuncinya menjadi `ip:<name>:<alamat>` dan `user:<name>:<id>`.
  - Sebelumnya setiap `RateLimit` membentuk kunci `ip:<alamat>` tanpa rute, sehingga semua limiter di atas satu store berbagi satu penghitung per alamat, dan yang menolak adalah ambang limiter yang kebetulan sedang diperiksa. Dua rute berambang berbeda (login 5, donasi 100) berarti 100 donasi dari satu kantor atau satu IP CGNAT mengunci login rekan sekantor — dan refresh sesi (ambang 60) ikut menghabiskan jatah login (ambang 5) di rute yang sama sekali berbeda.
  - Tanpa `Name`, bentuk kuncinya tidak berubah: aplikasi yang memasang satu limiter global lewat `router.Use` berperilaku persis seperti sebelumnya.
- **`RateLimitConfig.KeyFunc` + `PerKey`**: Ember berkunci hasil fungsi pemanggil (per akun, per tenant, per gabungan IP + email), menggantikan ember IP dan user. Kunci kosong dijawab 500, bukan diteruskan — limiter yang dipasang sebelum penyedia kuncinya tidak boleh menjadi tidak berefek tanpa suara.
- **`RetryAfterRateLimitStore`**: Antarmuka opsional di atas `RateLimitStore` yang mengembalikan sisa waktu ember. Middleware memakainya untuk header `Retry-After`; `DatabaseRateLimitStore` mengimplementasikannya. Store yang tidak mengimplementasikannya tetap bekerja, dengan `Retry-After` sebesar `ResetPeriod`.
- **`RateLimiter.CheckKeyLimit(ctx, key, limit)`**, **`IPKey`**, **`UserKey`**: Pemeriksaan satu kunci terhadap satu limit beserta durasi tunggunya; `CheckIPLimit` dan `CheckUserLimit` menjadi pembungkusnya.
- **`NewGCRARateLimitStore(db)`**: `RateLimitStore` token bucket (Generic Cell Rate Algorithm) di atas tabel `rate_limits` yang sama dengan `DatabaseRateLimitStore`, tanpa migrasi tambahan. Mengimplementasikan `RetryAfterRateLimitStore`.
  - Fixed window menutup kunci sampai window habis — pada window 15 menit, semua pengguna di balik satu IP CGNAT yang melewati ambang terkunci bersama sampai 15 menit. GCRA memulihkan kunci per laju `window/limit`: untuk 100 per 15 menit, satu request pulih tiap 9 detik.
  - Request yang ditolak **tidak menulis apa pun**. Pada fixed window, penolakan tetap menambah penghitung, sehingga klien yang mengulang selama ditolak — termasuk webhook penyedia pembayaran yang mengulang notifikasi — memperpanjang penolakannya sendiri.
  - Tidak ada lonjakan 2× di batas window, dan `Retry-After` menyatakan tunggu yang sebenarnya (satu interval sesudah burst), bukan window penuh.
  - Semantik ambangnya berbeda dan perlu dibaca ulang saat berpindah: `PerIP: 100, ResetPeriod: 15m` berarti *burst 100, lalu 1 tiap 9 detik*. `expires_at` menyimpan *theoretical arrival time*; `count` tidak dipakai. Jangan bergantian memakai kedua store atas kunci yang sama.
  - PostgreSQL: satu UPSERT atomik dengan `WHERE` pada `DO UPDATE`, baris hanya ditulis bila diizinkan; 40 goroutine atas satu kunci berkapasitas 10 meloloskan tepat 10 (`TestGCRARateLimitStore_PostgresConcurrentBurstAdmitsExactlyTheLimit`). SQLite: satu transaksi dengan keputusan dihitung di Go, karena SQLite tidak punya aritmetika interval yang sepadan.

### Fixed
- **`Retry-After` tidak lagi selalu sebesar window penuh**: Kunci yang ditolak pada menit ke-14 dari window 15 menit kini diberi tahu 60 detik, bukan 900. Nilainya dibulatkan ke atas ke detik, minimal 1.
- **Penolakan rate limit dicatat**: Setiap 429 ditulis lewat `slog.Default()` pada level Warn dengan `name`, `scope`, `path`, dan `retry_after_seconds`. Sebelumnya hanya kegagalan store yang dicatat, sehingga ambang yang terlalu ketat di produksi tidak terlihat dari mana pun.
- **Komentar `DatabaseRateLimitStore.Allow` menyebut "sliding window"**, padahal algoritmanya fixed window yang berjangkar pada request pertama. Komentarnya diperbaiki; algoritmanya tidak diubah di rilis ini.

---

## [v0.13.0] - 2026-09-05

### Added
- **`SSE(w, r, opts...)` / `Ctx.SSE(opts...)`**: Helper Server-Sent Events yang mengurus header (`Content-Type`, `Cache-Control`, `Connection`, `X-Accel-Buffering`), write deadline, heartbeat, dan deteksi klien pergi, sehingga handler cukup memanggil `Send` untuk tiap event. Closes [#24](https://github.com/dimframework/dim/issues/24).
  - **`WriteTimeout` mematikan SSE tanpa tanda**: `WriteTimeout` server (default 10 detik, atau `SERVER_WRITE_TIMEOUT` bila disetel — bawaannya 30 detik) adalah tenggat mutlak atas seluruh response, bukan per-tulisan, sehingga tiap SSE mati begitu tenggat itu lewat, berapa pun event yang sudah terkirim. Karena `EventSource` menyambung ulang sendiri, dari sisi pengguna stream-nya "jalan", hanya saja putus-sambung tiap 10/30 detik selamanya — dan tanpa `Last-Event-ID` yang bekerja, tiap sambung ulang itu kehilangan event yang lewat di sela-selanya. `SSE` menonaktifkan tenggat ini per-response lewat `http.ResponseController.SetWriteDeadline(zero time)`, terjangkau karena `wrapResponseWriter` mempertahankan `Unwrap()` (hasil #16).
  - **`LastEventID(r)` / `Ctx.LastEventID()`**: Membaca header `Last-Event-ID` yang dikirim otomatis oleh peramban saat menyambung ulang. dim tidak menyimpan atau mengirim ulang riwayat event dengan sendirinya — hanya handler yang tahu di mana riwayat itu tersimpan, jadi nilainya diserahkan sebagai string biasa.
  - **`SSEWriter.Close()` wajib dipanggil** (lewat `defer`, segera setelah `SSE` berhasil) sebelum handler return, supaya goroutine heartbeat berhenti dulu — net/http mulai menutup response tepat setelah handler kembali, dan tanpa menunggu heartbeat berhenti keduanya bisa menulis ke response secara bersamaan.
  - Framing (`id:`, `event:`, `data:`, pemecahan baris untuk data multi-baris) dan heartbeat (`WithHeartbeatInterval`, bawaan 15 detik) diurus otomatis; `SSEWriter.Done()` mengekspos selesainya `r.Context()` untuk menghentikan goroutine pengirim handler saat klien pergi.

---

## [v0.12.0] - 2026-08-25

### Added
- **`RunMigrationsIn(db, table, migrations)`**: Menjalankan migrasi dengan riwayatnya dicatat di tabel bernama `table`, yang boleh dikualifikasi schema (`myschema.migrations`). `RunMigrations` kini menjadi pembungkus tipis yang memanggilnya dengan `"migrations"`, sehingga perilaku lamanya identik. Closes [#22](https://github.com/dimframework/dim/issues/22).
  - Sebelumnya `ensureMigrationsTable` membuat tabel bernama `migrations` **tanpa kualifikasi schema**. Pada aplikasi yang berjalan tanpa `search_path` — misalnya kernel + modul yang tiap modulnya punya schema PostgreSQL sendiri dan seluruh SQL-nya dikualifikasi penuh — tabel pencatat mendarat di schema bawaan koneksi, bukan di schema modul yang sedang dimigrasi.
  - Ini pula yang membuat isolasi test berbasis prefix schema bekerja: tiap test butuh pencatatnya sendiri, kalau tidak dua test paralel berbagi satu riwayat.
  - Nama tabelnya divalidasi sebagai identifier SQL tak-terkutip (`tabel` atau `schema.tabel`) sebelum disisipkan ke query. Nama yang tidak sah ditolak sebelum apa pun dijalankan — nama tabel tidak dapat dikirim sebagai parameter query, sehingga validasi ini satu-satunya penjaganya.
  - Schema-nya harus sudah ada; dim tidak menjalankan `CREATE SCHEMA`.
- **`RollbackMigrationIn(db, table, migration)`**: Pasangan `RunMigrationsIn` — menghapus record dari tabel pencatat yang sama dengan yang mencatatnya. `RollbackMigration` menjadi pembungkusnya dengan `"migrations"`.
- **`SetMigrationSource(fn func() []Migration)`**: Mengganti sumber migrasi yang dibaca `migrate`, `migrate:list`, dan `migrate:rollback`.
  - `Register()` dipanggil dari `init()`, sehingga string SQL-nya beku sebelum program tahu ke schema mana ia akan bermigrasi. Aplikasi yang perlu merakit migrasinya saat runtime sebelumnya membuat ketiga perintah itu melihat registry kosong, dan terpaksa menulis ulang ketiganya.
  - Tidak dipanggil = perilaku sekarang, persis: sumbernya `GetAllMigrations()`. Panggil dengan `nil` untuk mengembalikannya ke registry global.
  - Slice yang dikembalikan `fn` selalu disalin dan diurutkan berdasarkan `Version` sebelum dipakai, sama seperti `GetAllMigrations()` — jaminan urutan dari [#20](https://github.com/dimframework/dim/issues/20) berlaku sama bagi sumber pengganti.
- **Flag `-table` pada `migrate`, `migrate:list`, dan `migrate:rollback`**: Menentukan tabel pencatat yang dipakai perintahnya. Tanpa flag = `migrations`, sama seperti sebelumnya.
  - Pada `migrate:rollback` flag ini sekaligus memberi cakupan. Atas satu riwayat global, `-step 3` dapat membatalkan satu migrasi kernel dan dua migrasi modul yang tidak berhubungan — satuannya "tiga terakhir", yang tidak punya makna domain. Dengan pencatat per schema, `-step 2` berarti dua migrasi terakhir **milik modul itu**.
  - Ikut melunakkan penolakan migrasi yatim yang masuk di v0.11.0: mencabut sebuah modul kini berarti `DROP SCHEMA <schema modul itu> CASCADE`, yang menghapus tabelnya dan riwayatnya sekaligus. Tidak ada baris yatim yang tersisa untuk mengunci rollback modul lain — perilaku `-allow-missing` sendiri tidak berubah.
  - `migrate:list` kini mengimplementasikan `FlaggedCommand`, sehingga `migrate:list -h` menampilkan daftar flag alih-alih help ringkas.

Seluruh tambahan di atas bersifat aditif. `Migration`, `Register`, `GetRegisteredMigrations`, `GetAllMigrations`, `RunMigrations`, dan `RollbackMigration` tidak berubah tanda tangan maupun perilakunya; aplikasi yang tidak memakai schema tidak melihat perbedaan apa pun.

---

## [v0.11.0] - 2026-08-22

### Added
- **`GetAllMigrations()`**: Mengembalikan gabungan migrasi framework dan migrasi aplikasi yang terdaftar via `Register()`, terurut berdasarkan `Version`. Dimaksudkan sebagai sumber tunggal urutan migrasi, sehingga `migrate`, `migrate:list`, dan `migrate:rollback` melihat urutan yang sama.
- **Flag `-allow-missing` pada `migrate:rollback`**: Meneruskan rollback dengan melewati migrasi yang tercatat di database tetapi kodenya tidak ada di registry. Tanpa flag ini perintahnya menolak berjalan — flag-nya menjadi jalan keluar bagi yang memang punya migrasi yatim dan tanpa itu akan terkunci dari rollback sama sekali.

### Fixed
- **`GetRegisteredMigrations()` tidak mengurutkan berdasarkan `Version`**: Doc comment-nya menjanjikan pengurutan, tetapi fungsinya hanya menyalin slice registry. Urutan jalan migrasi menjadi urutan `dim.Register()` dipanggil — yakni urutan `init()` package — bukan urutan `Version`. Closes [#20](https://github.com/dimframework/dim/issues/20).
  - Aplikasi yang menaruh seluruh migrasinya di **satu** package selamat tanpa menyadarinya: Go menjalankan `init()` sebuah package menurut urutan nama berkas, dan konvensi penamaan `20260802100100_create_partners_table.go` membuat urutan nama = urutan versi. Benar karena kebetulan, bukan karena dijamin.
  - Menggigit begitu migrasi tersebar ke lebih dari satu package — aplikasi modular yang tiap modulnya membawa migrasinya sendiri lalu di-blank-import dari `cmd/app`. Migrasi bernomor lebih besar dapat berjalan lebih dulu, dan `CREATE TABLE` ber-`REFERENCES` ke tabel yang belum lahir gagal.
  - Sulit ketahuan karena `RunMigrations` melewati versi yang sudah tercatat: **database yang sudah terisi tidak pernah menunjukkannya.** Yang gagal hanya database segar — deploy pertama di lingkungan baru, dan test yang membangun skema dari nol.
  - Pengurutan bersifat stabil, sehingga migrasi dengan `Version` kembar tetap mengikuti urutan pendaftarannya alih-alih berubah-ubah.
  - Ditambahkan `GetAllMigrations()` yang menggabungkan migrasi framework dan migrasi aplikasi lalu mengurutkan **slice gabungannya**. `migrate`, `migrate:list`, dan `migrate:rollback` kini memakainya sebagai sumber tunggal urutan. Sebelumnya ketiganya menyambung dengan `append(GetFrameworkMigrations(), GetRegisteredMigrations()...)` yang urut hanya karena versi framework kebetulan selalu lebih kecil.
  - `migrate:rollback` tidak pernah terdampak dan tetap berjalan menurun: urutannya berasal dari `ORDER BY version DESC` pada query, bukan dari registry, yang hanya dipakai untuk mencari fungsi `Down` berdasarkan versi.
- **`migrate:rollback` membongkar migrasi yang lebih tua saat ada migrasi yang kodenya hilang**: Baris yang tercatat di tabel `migrations` tetapi tidak ada di registry hanya diberi peringatan lalu dilewati, sementara rollback lanjut ke migrasi di bawahnya. Skema milik migrasi yang dilewati tetap hidup sementara dependensinya ikut dibongkar — kebalikan dari masalah urutan di atas.
  - Perintah kini **menolak berjalan dan tidak menyentuh apa pun** bila ada migrasi target yang fungsi `Down`-nya tidak tersedia, dengan menyebut versi mana yang bermasalah.
  - Flag baru **`-allow-missing`** menyediakan jalan keluar bagi yang memang punya migrasi yatim dan ingin melewatinya; tanpa itu, mereka akan terkunci dari rollback sama sekali.
  - Pesan "Rolling back N migration(s)" kini memakai jumlah sebenarnya, bukan nilai `-step` mentah — sebelumnya `-step 3` yang hanya mengerjakan 2 tetap melaporkan 3.
- **`migrate:list` salah menghitung `Pending`**: Rumusnya `len(migrations) - len(appliedMap)`, sehingga versi yang tercatat di database tetapi tidak ada di registry ikut mengurangi hitungan — angkanya bisa keliru, bahkan negatif. Dengan registry `{100, 200, 400}` dan database `{100, 200, 300}`, keluarannya berbunyi `Applied: 3 | Pending: 0` padahal migrasi `400` belum pernah dijalankan.
  - Hitungan kini diambil dengan menelusuri registry, bukan dari `len()`.
  - Versi yang hanya ada di database ditampilkan sebagai baris berstatus **`Orphan`** beserta ringkasannya sendiri. Sengaja dimunculkan, bukan disembunyikan: inilah yang menjelaskan mengapa `migrate:rollback` menolak berjalan.

---

## [v0.10.0] - 2026-08-08

### Changed
- **`BcryptCost` kini `var`, bukan `const`**: Sebagai `const` ia tidak dapat ditimpa dari luar paket — tidak lewat `TestMain`, tidak lewat build tag, tidak lewat apa pun selain fork atau `replace`. Bawaannya tetap `12`, sehingga tidak ada perubahan perilaku bagi yang tidak menyentuhnya. Closes [#18](https://github.com/dimframework/dim/issues/18).
  - ⚠️ **Catatan kompatibilitas**: `var` tidak dapat dipakai dalam ekspresi konstanta. Kode seperti `const myCost = dim.BcryptCost` atau `[dim.BcryptCost]byte{}` berhenti terkompilasi dan perlu diganti dengan variabel biasa. Pemakaian sebagai nilai — yang praktis mencakup semua pemakaian nyata — tidak terdampak.
  - **Alasannya biaya di bawah `-race`**: bcrypt Go murni adalah gelung akses memori yang rapat, dan race detector menginstrumentasi setiap akses. Terukur di mesin pengembang, **per hash**: cost 12 → 216 ms tanpa `-race` tetapi **1,91 dtk** dengan `-race`; cost 6 → 2,9 ms dan 29,6 ms. Test yang menembak endpoint login sampai rate limit menutup, atau yang menguji kesetaraan waktu-tanggap antara email tak dikenal dan kata sandi salah, memanggil bcrypt puluhan kali — cukup untuk menembus batas 10 menit bawaan `go test` dan mati sebagai `panic: test timed out` alih-alih melaporkan hasil.
  - Pemakai menurunkannya sekali di `TestMain`: `dim.BcryptCost = 6`. Sebaiknya berhenti di 6 atau 8 — pada cost 4 test kesetaraan waktu-tanggap masih lulus tetapi selisih yang diukurnya menyusut mendekati derau.
  - **Sengaja `var`, bukan dibaca dari environment.** Cost yang dapat disetel lewat env membuat satu salah ketik di produksi melemahkan setiap kata sandi — tanpa galat, tanpa gejala, dan baru ketahuan setelah basis data bocor. Sebagai `var`, ia hanya berubah oleh kode yang memang ditulis untuk mengubahnya.
  - Nilainya dibaca setiap kali `HashPassword` dipanggil. Setel sekali sebelum melayani request; mengubahnya saat request berjalan adalah data race.
- **`HashPassword` menolak `BcryptCost` di luar rentang `4..31`**: Konsekuensi langsung dari membuat nilainya dapat ditulis. bcrypt menukar cost di bawah `MinCost` dengan `DefaultCost`-nya sendiri (`10`) tanpa mengembalikan galat, sehingga `dim.BcryptCost = cfg.BcryptCost` dengan field yang tidak terisi — bernilai `0` — akan menghasilkan cost `10`, bukan `12`, tanpa galat dan tanpa gejala. Persis jenis pelemahan senyap yang alasan `var` ini justru ingin dihindari, jadi salah setel kini berbunyi. Cost di atas `31` memang sudah ditolak bcrypt sendiri; kini keduanya berperilaku sama.

### Testing
- **Test untuk `BcryptCost`** (baru): menjaga bawaan tetap `12` lewat konstanta `defaultBcryptCost` — diperiksa terhadap konstanta, bukan terhadap nilai saat test berjalan, agar tetap bermakna bila suatu saat paket ini sendiri menurunkan cost lewat `TestMain`. Ditambah satu test yang memastikan nilainya benar-benar sampai ke hash (dibaca ulang lewat `bcrypt.Cost`), dan satu yang menjaga penolakan cost di luar rentang.

---

## [v0.9.0] - 2026-08-08

### Added
- **`Router.RedirectTrailingSlash(enabled bool)`** (baru): Mengarahkan path yang tidak cocok ke padanannya yang hanya berbeda pada slash di akhir — `/users/7/` → `/users/7`, dan sebaliknya bila pola memang didaftarkan dengan slash. **Nonaktif secara default**, sehingga tidak ada perubahan perilaku bagi yang tidak memakainya.
  - Redirect hanya dilakukan bila padanannya benar-benar punya handler untuk metode yang sama. `POST /users/7/` pada route yang hanya melayani `GET` tetap `404` alih-alih diarahkan ke path yang juga akan gagal.
  - `301` untuk GET dan HEAD agar mesin pencari mengambil satu URL kanonik; `308` untuk metode lain karena `301` membuat sebagian klien mengubah `POST` menjadi `GET`. Query string ikut terbawa, dan `/` tidak pernah diredirect ke path kosong.
  - `405` didahulukan: path yang memang terdaftar dengan metode lain dijawab `405`, bukan diredirect. Setelah itu barulah redirect diperiksa, dan itu pun masih sebelum fallback `Static()` dan `SPA()` — tanpa urutan itu, wildcard `GET /{path...}` milik SPA akan menelan setiap path sebelum sempat diredirect.
  - Seperti route pada umumnya, registrasi `GET` tidak otomatis melayani `HEAD`; daftarkan `router.Head(...)` bila klien memvalidasi URL lewat HEAD.

### Fixed
- **Route berparameter melayani path yang lebih dalam**: `matchInternal` mengembalikan endpoint node saat ini tanpa memeriksa apakah path sudah habis dikonsumsi, sehingga `/m/{slug}` juga menjawab `/m/abc/x/y/z` dan `/campaign/{slug}/donate` menjawab `/campaign/x/donate/lagi`. URL yang tidak terdaftar merender halaman yang tampak sah alih-alih `404`, dan perayap dapat mengindeks URL tak terhingga di bawah satu route. Closes [#15](https://github.com/dimframework/dim/issues/15).
  - Endpoint node kini hanya dipakai bila `path == ""`. Route tanpa parameter tidak terdampak karena dilayani peta statis, bukan pohon radix — itu pula sebabnya test yang ada tidak menangkap bug ini.
  - ⚠️ **Perubahan perilaku**: `/m/abc/` (trailing slash) pada `/m/{slug}` kini `404`, konsisten dengan route statis yang memang sudah begitu. Untuk melayani seluruh sub-path, daftarkan catch-all secara eksplisit: `/m/{slug}/{rest...}`.
  - Catatan: path yang tidak cocok tetap diteruskan ke `Static()` dan `SPA()`. Pada aplikasi yang memakai `SPA()`, path tersebut menerima `index.html` lewat wildcard `GET /{path...}`, bukan `404` — sebagaimana mestinya untuk route sisi klien.
- **`405` dari cabang yang cocok sebagian menutupi cabang lain yang benar-benar cocok**: Penelusuran berhenti begitu sebuah cabang mengembalikan daftar metode, sehingga dengan `POST /user/new/{id}` dan `GET /user/{name}/{id}` terdaftar, `GET /user/new/5` dijawab `405` padahal ada handler yang cocok. Daftar metode kini dikumpulkan dan baru dilaporkan bila tidak ada satu pun cabang yang menghasilkan handler.
  - Parameter dari cabang yang gagal juga ikut dibersihkan; sebelumnya nilai yang tertinggal bisa terbawa ke handler yang akhirnya cocok.
- **Header `Allow` hanya memuat metode dari cabang pertama**: Pada contoh di atas, `DELETE /user/new/5` menjawab `405` dengan `Allow: POST` dan menyembunyikan `GET`. Metode kini digabungkan dari seluruh cabang yang path-nya cocok, lalu diurutkan dan dide-duplikasi, sesuai RFC 7231 §7.4.1.
- **`405` dari peta statis menutupi route pohon**: `serveTree` mengembalikan `405` begitu path ditemukan di peta statis dengan metode lain, tanpa pernah menengok pohon radix. Dengan `POST /user/new` dan `GET /user/{name}` terdaftar, `GET /user/new` dijawab `405` padahal handler `{name}` cocok — bug yang sama persis dengan kasus di `matchInternal`, hanya satu tingkat lebih atas. Metode dari peta statis kini menjadi kandidat `405` yang digabung dengan hasil pohon, dan `405` baru dikembalikan bila keduanya tidak menghasilkan handler. Header `Allow` ikut menggabungkan metode dari kedua jalur.
- **Anak parameter kedua pada level yang sama tak pernah terjangkau**: Pencocokan hanya mencoba anak parameter pertama, sedangkan pola yang hanya berbeda nama parameternya menghasilkan node terpisah. Dengan `/a/{id}` dan `/a/{slug}/edit` terdaftar, `/a/5/edit` tidak pernah sampai ke handler-nya. Seluruh anak parameter (dan catch-all) kini dicoba dengan backtracking, seperti anak statis.

### Testing
- **`router_tree_test.go`** (baru): Menguji pohon radix secara terpisah dari peta statis — kedalaman path, trailing slash, catch-all, `405` beserta header `Allow`, backtracking antar cabang, dan kebocoran parameter. Jalur pencocokan keduanya berbeda, sehingga test yang hanya memakai route statis tidak akan pernah menyentuh pohon.
- **`router_redirect_test.go`** (baru): Menguji `RedirectTrailingSlash` — default nonaktif, kedua arah redirect, query string, `308`, syarat metode, prioritas `405`, root, urutan terhadap fallback SPA, dan toggle konkuren di bawah `-race`.

---

## [v0.8.2] - 2026-08-03

### Fixed
- **`LoggerMiddleware` melumpuhkan SSE, streaming, dan WebSocket**: Pembungkus `http.ResponseWriter` yang dipakai untuk menangkap status code tidak menyediakan `Unwrap()` dan tidak meneruskan antarmuka opsional. Karena middleware ini lazim dipasang global lewat `router.Use`, seluruh handler di aplikasi kehilangan `http.Flusher`, `http.Hijacker`, dan `io.ReaderFrom`. Closes [#16](https://github.com/dimframework/dim/issues/16).
  - **SSE dan streaming**: tanpa `Flush`, respons tertahan di buffer sampai handler selesai. `http.NewResponseController(w).Flush()` pun mengembalikan `feature not supported` karena `Unwrap()` tidak ada — sehingga tidak ada jalan keluar dari sisi pemakai.
  - **WebSocket**: `w.(http.Hijacker)` gagal, sehingga `gorilla/websocket` dan `coder/websocket` menolak koneksi. Keduanya memakai type assertion langsung, bukan `ResponseController`.
  - **File statis**: `io.ReaderFrom` yang hilang membuat `Router.Static` kehilangan jalur cepat `sendfile` dan jatuh ke salin-buffer.
  - Pembungkus kini menyediakan `Unwrap()` dan memilih varian sesuai kemampuan writer aslinya, sehingga antarmuka yang dimiliki diteruskan apa adanya — dan yang tidak dimiliki tidak dipalsukan. Di HTTP/2 yang tanpa `Hijacker`, `w.(http.Hijacker)` tetap gagal sebagaimana mestinya alih-alih berhasil lalu error saat dipanggil.
  - `http.Pusher` tidak diteruskan (HTTP/2 server push tidak lagi didukung peramban arus utama); tetap terjangkau lewat `Unwrap()`.

### Changed
- **Log request yang koneksinya diambil alih ditandai `hijacked=true`**: Setelah `Hijack`, koneksi keluar dari kendali `net/http` dan status yang tercatat tidak lagi mewakili apa pun yang dikirim ke klien.

---

## [v0.8.1] - 2026-08-02

### Fixed
- **`DatabaseRateLimitStore.Allow` rusak di kedua driver**: Query UPSERT mengirim 5 argumen untuk teks query yang hanya punya 4 placeholder berbeda. Akibatnya rate limiting berbasis database tidak berefek sama sekali sejak diperkenalkan — paling berdampak pada proteksi brute force di endpoint login dan forgot-password.
  - **PostgreSQL**: pgx menolak setiap panggilan dengan `expected 4 arguments, got 5`. Karena `RateLimit` fail open, error ini membuat seluruh request diteruskan tanpa pembatasan.
  - **SQLite**: tidak ada error, tetapi `Rebind` mengganti setiap `$N` dengan `?` secara posisional sehingga placeholder yang dipakai ulang menggeser pemetaan argumen. `expires_at` ditimpa dengan waktu yang sudah lewat, sehingga counter ter-reset di setiap request berikutnya dan limit tidak pernah tercapai.
  - Setiap placeholder kini muncul tepat sekali dan argumen dikirim mengikuti urutan kemunculannya. Nilai yang sama dikirim dua kali sebagai placeholder terpisah.

### Changed
- **`RateLimit` kini mencatat kegagalan store**: Blok fail open sebelumnya kosong — hanya berisi komentar — sehingga rate limit yang mati tidak meninggalkan jejak apa pun. Kegagalan store kini dicatat via `slog.Default()` pada level Error, untuk cakupan IP maupun user. Perilaku fail open tetap dipertahankan agar API tidak ikut tumbang saat DB bermasalah.

### Testing
- **Test Postgres untuk `DatabaseRateLimitStore`** (baru): Ketiadaan test inilah yang membuat bug di atas lolos ke rilis.
- **Test SQLite lintas batas detik** (baru): Test SQLite yang lama menjalankan seluruh panggilannya dalam satu detik yang sama, sehingga salah-peta argumen kebetulan tidak berdampak dan tidak tertangkap.
- **CI kini menjalankan service PostgreSQL**: Sebelumnya seluruh test integrasi Postgres skip diam-diam karena `TEST_PG_HOST` tidak pernah di-set. Ditambahkan pula gate `gofmt` dan `go vet`.

---

## [v0.8.0] - 2026-08-02

### Security
- **`GetClientIP` sekarang aman secara default**: Fungsi tidak lagi membaca header `X-Forwarded-For`, `X-Real-IP`, atau `X-Forwarded`. Header-header ini dapat diisi sembarang oleh klien dan tidak dapat dipercaya tanpa verifikasi proxy. Sekarang `GetClientIP` hanya menggunakan `r.RemoteAddr`. Closes [#12](https://github.com/dimframework/dim/issues/12).
  - ⚠️ **Breaking Change**: Kode yang mengandalkan `GetClientIP` untuk membaca IP dari header proxy harus memasang middleware `ClientIP` dan menyetel `TRUSTED_PROXY_COUNT`.
  - `Ctx.ClientIP()` juga ikut berubah — tanpa middleware `ClientIP` sekarang mengembalikan `RemoteAddr`.
- **`GetClientIPWithTrustedProxies(r, trustedProxyCount int) string`** (baru): Fungsi pengganti untuk aplikasi yang berjalan di belakang proxy tepercaya. Membaca `X-Forwarded-For` dari kanan ke kiri sebanyak `trustedProxyCount` hop, sehingga entri yang ditambahkan klien di sebelah kiri tidak ikut dipercaya. Seluruh baris `X-Forwarded-For` digabungkan lebih dulu, karena sebagian proxy menambahkan baris header baru alih-alih menyambung ke baris yang ada.
  - **Contoh**: `dim.GetClientIPWithTrustedProxies(r, 1)` untuk aplikasi di belakang satu load balancer (Cloud Run, nginx, dll).
  - Jatuh kembali ke `RemoteAddr` bila `trustedProxyCount <= 0`, header tidak ada, jumlah entri lebih sedikit daripada `trustedProxyCount`, atau nilai pada posisi tersebut bukan IP yang sah.
  - ⚠️ Hanya aman bila aplikasi tidak dapat dihubungi langsung — seluruh trafik wajib melewati proxy tepercaya.
- **`ClientIPConfig` + middleware `ClientIP(config)`** (baru): Konfigurasi resolusi IP klien tingkat aplikasi, bukan per middleware. `ClientIP` meresolusi IP satu kali di awal request dan menyimpannya ke request context, sehingga rate limiting, logging, audit trail, `GetClientIP`, dan `Ctx.ClientIP()` semuanya membaca nilai yang sama.
  - Env: `TRUSTED_PROXY_COUNT` (default `0`). Nilai negatif ditolak saat `LoadConfig()`.
  - **Sebelum** (rentan): `PerIP` rate limit dapat dilewati dengan mengirim header `X-Forwarded-For` sembarang.
  - **Sekarang** (aman): Tanpa middleware `ClientIP`, seluruh komponen memakai `RemoteAddr`. Di belakang proxy, pasang `router.Use(dim.ClientIP(cfg.ClientIP))` sedini mungkin dalam chain.
- **`SetClientIP(r, ip)`** (baru): Menyimpan IP klien yang sudah diresolusi ke request context, mengikuti pola `SetRequestID`.
- **`Ctx.Request()`** dan **`Ctx.ResponseWriter()`** (baru): Akses ke `*http.Request` / `http.ResponseWriter` yang dibungkus, untuk kebutuhan yang belum punya helper di `Ctx`.

---

## [v0.7.3] - 2026-07-19

### Added
- **`Gone(w, message)`** / **`Ctx.Gone(message)`**: Mengirim response 410 Gone. Berguna untuk resource yang sudah tidak berlaku secara permanen seperti one-time link/token yang sudah expired. Closes [#10](https://github.com/dimframework/dim/issues/10).
- **`UnprocessableEntity(w, message, errors)`** / **`Ctx.UnprocessableEntity(message, errors)`**: Mengirim response 422 Unprocessable Entity. Berguna untuk request yang valid secara sintaktik tetapi melanggar aturan domain/bisnis (semantically invalid) — berbeda dari 400 (malformed) dan 409 (state conflict). Closes [#10](https://github.com/dimframework/dim/issues/10).
- **`MethodNotAllowed(w, message)`** / **`Ctx.MethodNotAllowed(message)`**: Mengirim response 405 Method Not Allowed. Berguna ketika endpoint ada tetapi HTTP method yang digunakan tidak didukung.
- **`ServiceUnavailable(w, message)`** / **`Ctx.ServiceUnavailable(message)`**: Mengirim response 503 Service Unavailable. Berguna ketika server tidak dapat menangani request sementara waktu, misalnya karena database tidak tersedia atau mode maintenance.

---

## [v0.7.2] - 2026-06-20

### Added
- **`PostgresDatabase.WritePool()` dan `ReadPools()` accessors**: Mengekspos `*pgxpool.Pool` yang mendasari `PostgresDatabase` untuk integrasi lanjutan — memungkinkan penggunaan pustaka yang membutuhkan akses `pgx` langsung seperti job queue (`riverqueue/river`) dan `LISTEN/NOTIFY` broker. Konsisten dengan pola escape-hatch `PostgresTx.PgxTx()` yang sudah ada. Interface `Database` tidak berubah; accessor hanya tersedia di tipe konkret `*PostgresDatabase` dan diakses via type assertion. Closes [#8](https://github.com/dimframework/dim/issues/8).

---

## [v0.7.1] - 2026-06-11

### Changed
- **`Validator.ErrorMap()` return type**: Changed from `map[string]string` to `FieldErrors` (type alias for `map[string]any`). This allows seamless integration with `BadRequest()` and `JsonError()` — no adapter function needed. All signatures updated; `FieldErrorsFrom()` is now redundant and can be removed in application code.
  - **Before**: `dim.BadRequest(w, msg, dim.FieldErrorsFrom(v.ErrorMap()))`
  - **After**: `dim.BadRequest(w, msg, v.ErrorMap())`
  - ⚠️ **Breaking Change**: Code that type-asserts `v.ErrorMap()` as `map[string]string` will panic. Type-assert as `map[string]any` instead, or use the typed accessor methods `v.Error(field string)` and `v.Errors(field string) []string`.

### Added
- **`Validator.WithFullErrors()` method**: Enables accumulating all errors per field instead of first-error-wins. Can be chained at start, middle, or end of the validation chain. After `WithFullErrors()` is called, subsequent rules collect all errors in `map[string][]string` internally and merge them into `FieldErrors` on `ErrorMap()`.
  - **Example**: `v := dim.NewValidator().WithFullErrors().Required(...).Email(...)`
  - Errors are returned as `FieldErrors{"field": []string{"error1", "error2"}}`

### Updated
- **Docs**: Updated `13-validation.md`, `14-error-handling.md`, and `07-response-helpers.md` to reflect the new `ErrorMap()` behavior, `WithFullErrors()` patterns, and removed `FieldErrorsFrom()` adapter usage.

---

## [v0.7.0] - 2026-06-08

### Added
- **`Ctx` helper (`dim.Of`)**: Added opt-in ergonomic wrapper that bundles `http.ResponseWriter` and `*http.Request` into a single `*Ctx` object. Reduces boilerplate in handlers that call many helpers — use `c := dim.Of(w, r)` and replace `dim.GetParam(r, "id")` with `c.Param("id")`, `dim.OK(w, data)` with `c.OK(data)`, etc. No breaking changes; existing handlers continue to work unchanged. Closes [#6](https://github.com/dimframework/dim/issues/6).
  - Request helpers: `Param`, `Query`, `Queries`, `Header`, `Cookie`, `AuthToken`, `User`, `Claims`, `RequestID`, `ClientIP`
  - `Bind(&v)` — decodes JSON request body into a struct
  - `Validate()` — shorthand for `dim.NewValidator()`
  - Response helpers: `JSON`, `OK`, `Created`, `NoContent`, `BadRequest`, `Unauthorized`, `Forbidden`, `NotFound`, `Conflict`, `InternalServerError`, `TooManyRequests`, `AppError`
- **`Ctx` docs**: Added "Ctx Helper — Ergonomic Syntax" section to `docs/07-response-helpers.md` with method tables, side-by-side comparison, and a complete `CreateUser` handler example.

---

## [v0.6.2] - 2026-06-04

### Changed
- **Pure Go SQLite driver**: Replaced `github.com/mattn/go-sqlite3` (CGO) with `modernc.org/sqlite` (pure Go). No CGO toolchain required — builds work out of the box on all platforms without a C compiler. API and behavior are unchanged.

---

## [v0.6.1] - 2026-05-30

### Added
- **`WithClaimsProvider` tests**: Added comprehensive tests for `WithClaimsProvider` to verify custom claims are correctly embedded in access tokens.
- **Authentication & Token API docs**: Added full API reference section for `AuthService`, `JWTManager`, `BrancaManager`, `ClaimsProvider`, and `Authenticatable` in `docs/23-api-reference.md`.
- **`WithClaimsProvider` docs**: Added usage guide for `WithClaimsProvider` in `docs/12-authentication.md`.

### Fixed
- **`BRANCA_KEY` not validated at startup**: `Validate()` now decodes `BRANCA_KEY` at startup and returns a descriptive error if the key is invalid (wrong length or format). Previously, an invalid key was only caught at runtime when `NewBrancaManager` was called.
- **`JWT_SECRET` always required even when using Branca**: `Validate()` no longer requires `JWT_SECRET` when `BRANCA_KEY` is set. If `BRANCA_KEY` is present, Branca is treated as the active token provider and JWT validation is skipped entirely.

---

## [v0.6.0] - 2026-05-07

### Added
- **Branca Token Provider**: Added `BrancaManager` as an alternative to `JWTManager`. Branca tokens encrypt the payload using XChaCha20-Poly1305 — claims are unreadable by the client, suitable for sensitive payloads or internal services.
- **`TokenManager` Interface**: Introduced `TokenManager` interface and `TokenClaims` type alias to abstract token operations. Both `JWTManager` and `BrancaManager` implement this interface, enabling provider switching without changing application code.
- **`NewAuthServiceWithManager`**: New constructor for `AuthService` that accepts any `TokenManager` implementation, enabling Branca (or future providers) to be used with `AuthService`.
- **`BrancaConfig`**: New config struct with `BRANCA_KEY`, `BRANCA_ACCESS_TOKEN_EXPIRY`, and `BRANCA_REFRESH_TOKEN_EXPIRY` environment variables.
- **Base64 PEM support for JWT keys**: `JWT_PRIVATE_KEY` and `JWT_PUBLIC_KEYS` now accept base64-encoded PEM content in addition to file paths and raw PEM strings — recommended for Docker/Kubernetes environments where newlines in env vars are problematic.
- **Hybrid static map + radix tree router**: Replaced `http.ServeMux` routing backend with a two-tier dispatch. Static routes (no URL parameters) are stored in an O(1) map; dynamic routes (`{param}`, `{path...}`) use a chi-style radix tree (O(k) per path segment). `http.ServeMux` is retained as a fallback for `Static()` and `SPA()` file serving only.
- **Migration database connection**: Added `NewMigrationDatabase` constructor and `DB_MIGRATION_HOST/PORT/USERNAME/PASSWORD` env vars for a dedicated migration database connection. Falls back to the Write connection when any field is unset. `WithMigrationDB` adds it to the CLI `Console`; `CommandContext.MigrationDB` exposes it inside migration commands.

### Changed
- **`RequireAuth` and `OptionalAuth`**: Parameter type changed from `*JWTManager` to `TokenManager` interface. Fully backward compatible — existing code passing `*JWTManager` continues to work unchanged.
- **`JWTManager.VerifyToken`**: Return type changed from `jwt.MapClaims` to `TokenClaims` (a type alias for `map[string]interface{}`). Fully backward compatible for map access patterns.

### Fixed
- **Branca base62 leading zeros**: `brancaBase62Encode`/`brancaBase62Decode` now preserve leading zero bytes in the token binary, preventing silent payload corruption when the header starts with `0x00`.
- **`decodeBrancaKey` ambiguous format detection**: Length guards ensure a 32-character raw key is never misinterpreted as base64, and base64 variants are only attempted at their canonical lengths (44 for std, 43 for raw-URL).
- **Branca reserved claim protection**: `GenerateAccessToken` now returns an error if `extraClaims` contains a reserved key (`sub`, `sid`, `jti`, `email`, `iat`, `exp`, `nbf`, `typ`), preventing silent overwrite of internal claims.

---

## [v0.5.0] - 2026-02-10

### Added
- **Auth Middleware Flexibility**: Added Functional Options pattern to `RequireAuth` middleware (`WithBearerToken`, `WithCookieToken`) allowing token extraction from Headers or Cookies.
- **CORS Support for Exposed Headers**: Added `ExposedHeaders` to `CORSConfig` and support for `CORS_EXPOSED_HEADERS` environment variable.
- **CSRF Token Expiration**: Added `CookieMaxAge` to `CSRFConfig` and `CSRF_COOKIE_MAX_AGE` environment variable (default: 12 hours) to allow CSRF cookies to expire.
- **CORS Vary Header**: Added `Vary: Origin` header to CORS responses to prevent cache poisoning.

### Changed
- **CSRF Error Code**: Changed CSRF validation failure status code from `403 Forbidden` to `419 Authentication Timeout` (Custom Status) to better distinguish CSRF issues from permission issues.
- **CORS Preflight Status**: Changed CORS preflight response status from `200 OK` to `204 No Content`.
- **CORS Logic**: Updated CORS middleware to pass through non-CORS `OPTIONS` requests (requests without `Origin` header) instead of swallowing them.
- **CORS Max-Age**: Fixed bug in `Access-Control-Max-Age` header where integer value was incorrectly converted to string.
- **Documentation**: Updated `middleware.md`, `configuration.md`, and `security.md` with new configuration options and best practices.
