# crate

Pindahkan sebuah project antar mesin tanpa ikut membawa dependensinya, tapi
tetap membawa riwayat `.git` dan file `.env`, sehingga begitu sampai di mesin
tujuan kamu bisa langsung kerja.

Satu binary, tanpa runtime dan tanpa 7-Zip. Jalan di Linux maupun Windows.

```
crate jai-school                                  # → jai-school-0917-0830.tar.zst
crate jai-school-0917-0830.tar.zst jai-school     # bongkar di mesin tujuan
```

## Kenapa ada

Meng-`zip` folder project apa adanya berarti ikut menyeret `node_modules`,
virtualenv dan mirror paket offline — di jai-school itu sekitar **3,5 GB**, dan
hampir semuanya bisa diunduh ulang atau memang sudah ada di mesin tujuan. Tapi
`git archive` juga bukan jawaban: ia membuang `.git` dan semua file `.env`,
padahal justru itu yang bikin kamu bisa langsung lanjut kerja begitu mendarat.

`crate` mengambil jalan tengah: bawa working tree apa adanya, buang yang berat
dan bisa dibangun ulang, lalu di mesin tujuan pakai kembali yang sudah ada di
sana.

Di jai-school hasilnya **25 MB dalam 1,5 detik**, dibanding ~3,5 GB.

## Pack

```
crate [flag] <folder-project>
```

Arsip ditulis ke folder saat ini dengan nama `<nama-folder>-MMDD-HHMM.tar.zst`.

**Yang dibuang** — berdasarkan isi folder, bukan nama yang dihardcode:

| Kelas | Dikenali dari |
|---|---|
| `venv` | nama mengandung `venv` (`.venv`, `venv-backup`, `venv_lama`), **atau** ada `pyvenv.cfg`, **atau** ada `bin/activate` / `Scripts/activate.bat` di dalamnya |
| `node_modules` | nama mengandung `node_modules` (`node_modules_bak`, `node_modules.old`) |
| `bundle` | nama `bundle`, `bundle-*`, atau `*-bundle` |

Marker file itulah yang bikin venv bernama `env/` atau `py312/` tetap ketahuan.
Sebaliknya, `environment/` dan `bundler/` tidak ikut kena.

Ditambah sampah tetap: `__pycache__`, `.pytest_cache`, `.mypy_cache`,
`.ruff_cache`, `.idea`, `.vscode`, `logs/`, `tmp/`, `*.pyc`, `*.pyo`, `*.log`,
serta arsip lama (`*.tar.zst`, `*.7z`, `*.zip`) yang tergeletak di root project.

**Yang selalu dibawa, apa pun aturan di atas:**

- **`.git` seutuhnya**, termasuk `.git/logs/` (reflog).
- **Semua file `.env`** — `.env`, `.env.docker`, `backend/.env`,
  `frontend/.env`, dan seterusnya.
- **Semua file yang dilacak git.** Kalau sebuah folder ada di daftar sampah tapi
  isinya dilacak git — di jai-school `.idea/` begitu — file yang dilacak tetap
  ikut. Tanpa ini, `git status` di mesin tujuan akan langsung terlihat kotor.

### Flag

| Flag | Arti |
|---|---|
| `-n`, `--dry-run` | tampilkan rencananya lengkap dengan ukuran tiap folder yang dilewati, jangan tulis apa pun |
| `-o`, `--out DIR` | folder tempat arsip ditulis |
| `-l`, `--level` | `fast` \| `normal` \| `better` \| `max` |
| `--include-venv` / `--include-node-modules` / `--include-bundles` | ikutkan kelas itu |
| `-x`, `--exclude POLA` | buang tambahan, boleh diulang |
| `--password` | enkripsi arsip |
| `-v` / `-q` | rinci / senyap |

`--include-bundles` tanpa `-l` otomatis turun ke `fast`: isi bundle adalah wheel
dan tarball yang sudah terkompresi, level tinggi cuma buang waktu.

## Restore

```
crate [flag] <arsip> <folder-tujuan>
```

1. Folder tujuan dibersihkan — **semua dihapus** kecuali folder dependensi yang
   tidak dibawa arsip (venv, node_modules, bundle) dan folder induk yang
   diperlukan untuk menjangkaunya.
2. Arsip diekstrak ke situ.

Jadi kalau mesin tujuan sudah punya `backend/.venv` dan
`frontend/node_modules`, keduanya tetap di tempat dan tidak perlu disalin ulang.

Yang dipertahankan ditentukan oleh **manifest di dalam arsip**, bukan oleh flag:
restore mempertahankan persis kelas yang dibuang waktu pack. Jadi kalau kamu
pack dengan `--include-bundles`, arsipnya membawa bundle sendiri dan restore
tidak akan menyimpan bundle basi di mesin tujuan. Tidak ada flag yang perlu
kamu cocokkan antara dua mesin.

`-n` menampilkan apa yang akan dihapus dan apa yang dipertahankan tanpa
menyentuh apa pun. Pakai itu dulu kalau ragu.

## Hal yang perlu kamu tahu

- **`.git` di folder tujuan selalu dihapus.** Riwayat yang dipakai selalu yang
  datang dari arsip. Commit lokal di mesin tujuan yang belum di-push akan
  hilang. Ini memang disengaja.
- **Arsip berisi file `.env`, jadi berisi rahasia.** Untuk transfer lewat
  flashdisk, email, atau media lain yang tidak kamu percaya, pakai
  `--password`: arsip dienkripsi AES-256-GCM dengan kunci turunan scrypt.
  Passwordnya diminta interaktif (atau lewat environment `CRATE_PASSWORD`) dan
  tidak pernah lewat argumen command line, supaya tidak bocor ke daftar proses
  dan history shell.
- **`.venv`/`node_modules` yang dipertahankan berasal dari mesin tujuan, bukan
  dari arsip.** Kalau `git status` menunjukkan lockfile berubah, jalankan
  `uv sync` / `npm ci` sendiri. `crate` sengaja tidak menjalankannya untukmu.
- **Permission bit ikut terbawa** karena formatnya tar. Kalau pack dilakukan di
  Windows (yang tidak punya exec-bit), mode diambil dari index git, jadi
  `deploy/linux/*.sh` tetap sampai dalam keadaan bisa dijalankan di Linux.
- **Line ending**: pack di Windows lalu restore di Linux masih bisa memunculkan
  CRLF di working tree. Kalau itu terjadi, `git add --renormalize .`.
- **Pengaman**: `crate` menolak restore ke root filesystem, ke home directory,
  atau ke path yang terlalu dekat dengan root. Kalau arsipnya kebetulan berada
  di dalam folder tujuan, ia disalin dulu ke folder temporer supaya tidak ikut
  terhapus. Selain itu tidak ada konfirmasi interaktif — pakai `-n`.

## Build & pasang

```
./build.sh          # → dist/crate dan dist/crate.exe
go test ./...
```

Linux: salin `dist/crate` ke `~/.local/bin/`.
Windows: salin `dist/crate.exe` ke folder mana pun yang ada di `PATH`.

Butuh Go 1.22+ untuk build. Binary hasilnya statis (`CGO_ENABLED=0`) dan tidak
butuh apa-apa di mesin tujuan.

## Format arsip

`tar` di dalam `zstd`, opsional dibungkus AES-256-GCM. Entri pertama selalu
`.crate-manifest.json`, yang mencatat asal, cabang dan commit git, serta kelas
folder yang dibuang — itulah yang dibaca sisi restore. Arsip biasa bisa dibuka
tool apa pun: `tar --zstd -tf arsip.tar.zst`.
