# crate

Pindahkan sebuah project antar mesin tanpa membawa yang berat. Default-nya
hanya **source code** yang dibawa, plus file `.env` sebagai referensi. Kalau
butuh semuanya, termasuk riwayat `.git`, pakai `--full`.

Satu binary, tanpa runtime dan tanpa 7-Zip. Jalan di Linux maupun Windows.

```
crate jai-school                                  # → jai-school-0917-0830.tar.zst (source saja)
crate jai-school-0917-0830.tar.zst jai-school     # timpa source di mesin tujuan
crate --full jai-school                           # bawa semuanya, termasuk .git
```

## Pack (default: source saja)

```
crate [flag] <folder-project>
```

Arsip ditulis ke folder saat ini dengan nama `<nama-folder>-MMDD-HHMM.tar.zst`.

**Yang dibawa:**

- file yang dilacak git,
- file baru yang belum di-commit tapi **tidak** di-ignore,
- **semua file `.env*`**, walaupun di-ignore, termasuk yang ada di folder yang
  di-ignore (misalnya `config/local/.env`).

**Yang ditinggal:**

- `.git`,
- semua yang cocok dengan `.gitignore` (dibaca lewat git sendiri, jadi
  `.gitignore` di subfolder dan `.git/info/exclude` juga berlaku),
- folder dependensi: venv, `node_modules`, bundle (lihat tabel di bawah),
- folder hasil build, **walaupun lupa dimasukkan ke `.gitignore`**: `dist`,
  `build`, `out`, `bin`, `obj`, `target`, `coverage`, `.next`, `.nuxt`,
  `.svelte-kit`, `.angular`, `.turbo`, `.parcel-cache`, `.gradle`, `.cache`, `.vs`,
- sampah: `__pycache__`, `.pytest_cache`, `.mypy_cache`, `.ruff_cache`, `.idea`,
  `.vscode`, `logs/`, `tmp/`, `*.pyc`, `*.pyo`, `*.log`, `.DS_Store`,
  `Thumbs.db`, serta arsip lama (`*.tar.zst`, `*.7z`, `*.zip`) di root project.

- **file yang lebih besar dari 1 MB** (video, gambar besar, dump, dsb.),
  termasuk yang dilacak git. Daftarnya selalu ditampilkan beserta ukurannya.
  Ubah batasnya dengan `--max-size 5M`, atau matikan dengan `--max-size 0`.
  File `.env` selalu ikut berapa pun ukurannya.

File yang **dilacak git** selalu ikut, walaupun ada di folder dengan nama
seperti di atas (misalnya `bin/deploy.sh` yang di-commit). Pengecualiannya
hanya batas ukuran dan `-x`.

Hati-hati dengan lockfile besar: `package-lock.json` atau `pnpm-lock.yaml`
di project besar bisa lebih dari 1 MB. Kalau muncul di daftar file yang
dilewati, naikkan `--max-size`.

Kalau folder project bukan repo git, atau git tidak terpasang, `.gitignore`
tidak bisa dibaca. Yang dipakai hanya aturan bawaan di atas, dan crate akan
memberi peringatan.

## Pack `--full`

Membawa seluruh working tree apa adanya, termasuk **`.git` seutuhnya**
(dengan reflog) dan file yang di-ignore. Yang dibuang hanya folder dependensi
dan sampah. File yang dilacak git di folder sampah (misalnya `.idea/` yang
di-commit) tetap ikut, supaya `git status` di mesin tujuan tidak langsung kotor.

Folder dependensi dikenali dari isinya, bukan dari nama yang dihardcode:

| Kelas | Dikenali dari |
|---|---|
| `venv` | nama mengandung `venv` (`.venv`, `venv-backup`, `venv_lama`), **atau** ada `pyvenv.cfg`, **atau** ada `bin/activate` / `Scripts/activate.bat` di dalamnya |
| `node_modules` | nama mengandung `node_modules` (`node_modules_bak`, `node_modules.old`) |
| `bundle` | nama `bundle`, `bundle-*`, atau `*-bundle` |

Marker file itulah yang bikin venv bernama `env/` atau `py312/` tetap ketahuan.
Sebaliknya, `environment/` dan `bundler/` tidak ikut kena.

### Flag

| Flag | Arti |
|---|---|
| `-n`, `--dry-run` | tampilkan rencananya lengkap dengan ukuran tiap folder yang dilewati, jangan tulis apa pun |
| `--full` | bawa seluruh working tree termasuk `.git` |
| `--max-size UKURAN` | mode source: lewati file lebih besar dari ini (default `1M`; `500K`, `2G`; `0` = tanpa batas) |
| `-o`, `--out DIR` | folder tempat arsip ditulis |
| `-l`, `--level` | `fast` \| `normal` \| `better` \| `max` |
| `--include-venv` / `--include-node-modules` / `--include-bundles` | ikutkan kelas itu (di mode source tetap tidak ikut kalau di-ignore git) |
| `-x`, `--exclude POLA` | buang tambahan, boleh diulang; berlaku juga untuk `.env` dan file yang dilacak git |
| `--password` | enkripsi arsip |
| `-v` / `-q` | rinci / senyap |

`--include-bundles` tanpa `-l` otomatis turun ke `fast`: isi bundle adalah wheel
dan tarball yang sudah terkompresi, level tinggi cuma buang waktu.

## Restore

```
crate [flag] <arsip> <folder-tujuan>
```

Cara restore ditentukan oleh **manifest di dalam arsip**, bukan oleh flag.

### Arsip source (default)

Source **ditimpa di atas** folder tujuan. **Tidak ada yang dihapus**: `.git`,
venv, `node_modules`, hasil build dan file lain milik mesin tujuan tetap di
tempatnya.

Sebelum menulis, setiap file dibandingkan dengan file yang sudah ada:

- **Isinya sama**, atau **bedanya hanya line ending CRLF/LF**: file tujuan
  tidak disentuh sama sekali, isi maupun tanggalnya. Masalah CRLF saat pindah
  Windows ↔ Linux tidak membuat semua file terlihat berubah.
- **Isinya memang berubah**: file ditulis dengan **line ending yang dipakai
  file lama di tujuan**. Kalau file lama LF, hasilnya LF; kalau CRLF, hasilnya
  CRLF. Kalau file lama campuran, file disalin apa adanya.
- **Belum ada di tujuan**: disalin apa adanya.
- File binary (mengandung byte NUL) selalu dibandingkan dan disalin byte per
  byte, tanpa konversi.

Yang diabaikan hanya line ending. Beda spasi atau indentasi tetap dianggap
perubahan.

File yang dilewati karena terlalu besar juga tidak disentuh: versi yang sudah
ada di tujuan tetap di tempatnya.

File di tujuan yang tidak ada di arsip (kemungkinan sudah dihapus di mesin
asal) **dibiarkan**. Kalau folder tujuan repo git, crate menampilkan daftarnya
supaya kamu bisa menghapusnya sendiri.

`-n` menampilkan file mana yang akan dibuat dan diperbarui, tanpa menulis
apa pun.

### Arsip `--full`

1. Folder tujuan dibersihkan — **semua dihapus** kecuali folder dependensi yang
   tidak dibawa arsip (venv, node_modules, bundle) dan folder induk yang
   diperlukan untuk menjangkaunya.
2. Arsip diekstrak ke situ.

Jadi kalau mesin tujuan sudah punya `backend/.venv` dan
`frontend/node_modules`, keduanya tetap di tempat dan tidak perlu disalin ulang.
Restore mempertahankan persis kelas yang dibuang waktu pack: kalau kamu pack
dengan `--include-bundles`, arsipnya membawa bundle sendiri dan restore tidak
akan menyimpan bundle basi di mesin tujuan.

`-n` menampilkan apa yang akan dihapus dan apa yang dipertahankan tanpa
menyentuh apa pun. Pakai itu dulu kalau ragu.

## Hal yang perlu kamu tahu

- **Perbarui crate di kedua mesin.** crate versi lama tidak mengenal arsip
  source dan akan me-restore-nya seperti arsip full, artinya **menghapus isi
  folder tujuan termasuk `.git`**. crate versi baru menolak arsip dari versi
  yang lebih baru darinya.
- **Restore `--full` selalu menghapus `.git` di folder tujuan.** Riwayat yang
  dipakai selalu yang datang dari arsip. Commit lokal di mesin tujuan yang
  belum di-push akan hilang. Ini memang disengaja.
- **Arsip berisi file `.env`, jadi berisi rahasia.** Untuk transfer lewat
  flashdisk, email, atau media lain yang tidak kamu percaya, pakai
  `--password`: arsip dienkripsi AES-256-GCM dengan kunci turunan scrypt.
  Passwordnya diminta interaktif (atau lewat environment `CRATE_PASSWORD`) dan
  tidak pernah lewat argumen command line, supaya tidak bocor ke daftar proses
  dan history shell.
- **`.venv`/`node_modules` di mesin tujuan bukan berasal dari arsip.** Kalau
  lockfile berubah, jalankan `uv sync` / `npm ci` sendiri. `crate` sengaja
  tidak menjalankannya untukmu.
- **Permission bit ikut terbawa** karena formatnya tar. Kalau pack dilakukan di
  Windows (yang tidak punya exec-bit), mode diambil dari index git, jadi
  `deploy/linux/*.sh` tetap sampai dalam keadaan bisa dijalankan di Linux.
  Restore source hanya menambahkan exec-bit yang hilang, tidak pernah
  mencabutnya.
- **Line ending**: restore source menangani CRLF/LF seperti dijelaskan di atas.
  Restore `--full` menyalin apa adanya, jadi pack di Windows lalu restore di
  Linux masih bisa memunculkan CRLF; kalau itu terjadi, `git add --renormalize .`.
- **Pengaman**: `crate` menolak restore ke root filesystem, ke home directory,
  atau ke path yang terlalu dekat dengan root. Untuk restore `--full`, kalau
  arsipnya kebetulan berada di dalam folder tujuan, ia disalin dulu ke folder
  temporer supaya tidak ikut terhapus. Tidak ada konfirmasi interaktif — pakai `-n`.

## Build & pasang

```
./build.sh          # → dist/crate dan dist/crate.exe
go test ./...
```

Linux: salin `dist/crate` ke `~/.local/bin/`.
Windows: salin `dist/crate.exe` ke folder mana pun yang ada di `PATH`.

Butuh Go 1.22+ untuk build. Binary hasilnya statis (`CGO_ENABLED=0`) dan tidak
butuh apa-apa di mesin tujuan.

## Rilis

Push tag berawalan `v`, dan GitHub Actions
(`.github/workflows/release.yml`) akan menjalankan test, membangun binary, lalu
membuat GitHub Release:

```
git tag v1.0.0
git push origin v1.0.0
```

Release berisi `crate-linux-amd64` (Ubuntu/Linux), `crate-windows-amd64.exe`,
dan `SHA256SUMS`. Versi dari tag tertanam di binary (`crate --version`). Tag
dengan tanda hubung, misalnya `v1.0.0-rc1`, dirilis sebagai pre-release.
Kalau test gagal, release tidak dibuat.

Pasang dari release:

```
# Ubuntu/Linux
curl -L -o ~/.local/bin/crate https://github.com/arif-rachim/crate/releases/latest/download/crate-linux-amd64
chmod +x ~/.local/bin/crate
```

Windows: unduh `crate-windows-amd64.exe` dari halaman Releases, ganti namanya
jadi `crate.exe`, lalu taruh di folder yang ada di `PATH`.

## Format arsip

`tar` di dalam `zstd`, opsional dibungkus AES-256-GCM. Entri pertama selalu
`.crate-manifest.json`, yang mencatat asal, cabang dan commit git, mode
(`source` atau `full`), serta kelas folder yang dibuang — itulah yang dibaca
sisi restore. Arsip biasa bisa dibuka
tool apa pun: `tar --zstd -tf arsip.tar.zst`.
