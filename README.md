# agent-context

LLM kodlama ajanları için **harness-bağımsız kalıcı hafıza** ve onu yöneten `ctx` aracı.
İki katmanı vardır:

- **Proje hafızası** — bir ürün hakkında bilinenler (`<proje>/.memory`): kararlar,
  tuzaklar, sistemin nasıl çalıştığı, açık işler.
- **Genel (kişisel) katman** — kullanıcı ve makinesi (`~/.memory`): kim olduğu, kuralları,
  son oturumlar, makine kurulumu. Her yerden ulaşılır, proje oturumuna bedel ödetmez.

Bilgi Markdown + Git'te yaşar. Claude auto-memory, editör gömülü hafızası ve
benzerleri **kanonik değildir** — yalnız önbellek/adapter'dır. Amaç: harness
değişince bilginin ölmemesi.

Standart: [`SPEC.md`](SPEC.md) · Sürüm: `VERSION` · Bağımlılık: **yok**
(Go; derlemek için `go`, çalışma zamanında yalnız `x/text`)

## Kurulum

[`latest-build`](https://github.com/Xeressa7/agent-context/releases/tag/latest-build)
yayınından platformun dosyasını indir ve kendini kurmasını söyle (`go` gerekmez):

```sh
chmod +x ctx-<build>-linux-amd64 && ./ctx-<build>-linux-amd64 install   # Windows: ctx-<build>-windows-amd64.exe install
# PATH'e: ~/.local/share/agent-memory/bin

ctx bootstrap --global                  # kişisel katman (bir kez, makine başına)
cd <proje> && ctx bootstrap --project <ad>   # proje hafızası (proje başına)
```

Canlı kurulum `${XDG_DATA_HOME:-~/.local/share}/agent-memory/bin/` altındadır ve geliştirme
checkout'undan ayrıdır. Eski `~/.agent-context/bin/ctx` yolu çalışmaya devam eder: canlı
kurulum varsa onu koşar. Kaynaktan kurmak için `go build -o bin/ctx.bin ./go/cmd/ctx`
(Windows: `bin/ctx.exe`), sonra o binary ile `install`.

## İki katman — bir oturum ne görür

Bir oturum en çok iki katman görür: çalışma dizininden yukarı doğru bulunan en yakın
`context.yaml`'ın **proje hafızası** ve `~/.config/agent-context/config.yaml`'ın gösterdiği
**genel katman**. Kural: proje oturumu kişisel bilgi için neredeyse hiç bedel ödemez;
kişisel bilgi, kullanıcının konu olduğu yerde gelir.

| | Proje oturumu (`~/Dev/proje`) | Proje dışı oturum (`~`, masaüstü, …) |
|---|---|---|
| Oturum başı | proje haritası + tek satır kişisel referans | kimlik paketi + kişisel harita |
| Kullanıcının kuralları | `~/.claude/CLAUDE.md` importu — her oturum, her alt ajan | aynı |
| "Nerede kalmıştık?" | `ctx recap`: önce projenin `CURRENT.md`'si, sonra kimlik | kimlik + son oturumlar |
| `ctx search` | yalnız proje (`--layer genel` ile kişisel) | kişisel |
| Dosyaya dokununca | proje notları + makine dosyasının tam yolunu anan kişisel not | kişisel |
| Kapanış | `ctx close --note …`; katman notun yolundan anlaşılır | aynı; kod durumu kapısı yok |

**Kimlik paketi** (`~/.memory/profil/`): `Kimlik.md` (kim, nasıl hitap edilir),
`Kurallar.md` (düzeltmelerden çıkan kurallar), `Son-Oturum.md` (devir kartları),
`Konular.md` (süren konular). Kuralları `ctx rule "kural — gerekçe"` ekler; devir
kartlarını oturum kapanış kancası **kendisi** yazar — ajana "oturum sonunda şunu yaz"
görevi verilmez, çünkü oturumun bittiği ajana söylenmez.

Neden kurallar kancayla değil `~/.claude/CLAUDE.md` ile: kanca çıktısı yalnız ana
oturuma gider, alt ajanlar onu görmez; CLAUDE.md her projede, her alt ajanda ve
`/compact` sonrası yüklenir. Oturum başı enjeksiyonun tamamı 9.000 karakterle
sınırlıdır (Claude Code 10.000'in üstünü dosyaya döker ve modele yalnız önizleme
gösterir). Ayrıntı: [`SPEC.md`](SPEC.md) "Genel katman".

## Güncelleme

Kendiliğinden olur: oturum kapanışında, en çok 6 saatte bir (hatadan sonra 30 dakika),
arka planda ve sessizce. `master`'a giren her değişikliği CI test eder, geçerse
`latest-build` yayınına koyar; canlı binary oradan yalnız **ileri** gider. İndirilen dosya
boyut + SHA-256 ile doğrulanır, bir kez çalıştırılıp beklenen build olduğu görülür, sonra
eskisinin yerine geçer; geçemezse eskisi geri konur.

```sh
ctx version               # hangi build
ctx self-update --check   # yalnız bakar
ctx self-update           # beklemeden şimdi güncelle
ctx doctor                # canlı build, son başarılı denetim, son hata
```

`CTX_NO_UPDATE=1` güncellemeyi kapatır. `CTX_DEV=1` ile `bin/ctx` canlı kurulumu atlayıp
checkout'un kendi derlemesini koşar; checkout'un binary'si asla kendini değiştirmez.

Yeni bir projede, proje kökünde:

```sh
ctx bootstrap --project myapp --components "api,web"
ctx bootstrap --project myapp --dry-run      # önce ne yapacağını göster
```

Hafıza varsayılan olarak proje içinde, `.gitignore`'lu `.memory/` klasörüne
kurulur (kendi Git reposu olarak; projenin reposuna girmez). Bir ürünün birden
çok reposu tek hafızayı paylaşacaksa dışarıda kurun:
`--memory-path ../myapp-memory` — bu durumda `.gitignore`'a dokunulmaz.

Dört adım: hafıza iskeleti + adapter dosyaları (`context.yaml`, AGENTS router,
`CLAUDE.md`, `ctx-search`/`ctx-write`/`ctx-close` skill'leri — hem `.agents/skills/` (Codex/agents)
hem `.claude/skills/` (Claude Code) altına) +
bulunulan reponun hafızanın `consumers` listesine kaydı →
`SessionStart` kancaları
(`settings.json`'a kaydedilir) → hafıza deposunda pre-commit kalite kapısı →
harita bloğu + sağlık kontrolü.

**İdempotent ve yıkıcı değildir**: ikinci koşum hiçbir şeyi değiştirmez;
mevcut kancaların, ilgisiz ayarların ve projenin kendi `core.hooksPath`'inin
üstüne yazmaz. İkisi de teste bağlı (`go/internal/cli/bootstrap_test.go`).

Skill dosyası şablondan farklıysa (eski sürüm ya da elle değişiklik) bootstrap
raporlar ve dokunmaz; şablonla ezmek için `ctx bootstrap --project <ad> --update-skills`.
Eski adlı skill dizinleri (`ctx-ara`/`ctx-yaz`/`ctx-kapat`) yeni adlarına taşınır.

## Komutlar

Bayrak adları İngilizcedir. Eski Türkçe adlar (`--yaz`, `--kuru`, `--kontrol`,
`--tam`, `--not`, `--yok`, `--tarihce`, `--proje`, `--arac`, `--sebep`) eski
alias olarak çalışmaya devam eder; yardım metninde görünmez.

| Komut | Ne yapar |
|---|---|
| `ctx search "<sorgu>"` | Kapsama göre filtreli arama; alan ağırlıklı, aksan-duyarsız |
| `ctx index [--write]` | Her-zaman-yüklü not haritası (hook + `AGENTS.md` bloğu) |
| `ctx validate [--full]` | Not + task/OPEN.md tutarlılığı; `--full` ile PII/secret taraması |
| `ctx close --note <yol>` / `--none "<gerekçe>"` | Oturumu capture kararıyla kapatır |
| `ctx migrate` | Eski `lifecycle` alanını `status` + `scope`'a çevirir |
| `ctx doctor` | Kurulum sağlığı |
| `ctx install` / `ctx self-update [--check]` / `ctx version [--json]` | Canlı kurulum, güncelleme, build kimliği |
| `ctx init` / `ctx bootstrap` | Yeni proje kurulumu |
| `ctx bootstrap --global` | Her yerde görünen kişisel hafıza (`~/.memory`, genel katman — SPEC "Genel katman"); cwd'ye yazmaz |
| `--layer proje\|genel` | `search` · `index` · `validate` · `close`'ta katman seçer; varsayılan birincil katman (proje içinde proje) |
| `ctx hook index` / `hook capture-check` | SessionStart kancaları (harness çağırır) |
| `ctx hook flush` | SessionEnd/PreCompact kancası: ham oturum dökümünü `sessions/.pending/`e düşürür |
| `ctx audit [--top N]` | Geçerli/Tarihçe düzenine geçmesi gereken notları sıralar (salt okunur) |
| `ctx stale [--all \| --since TARIH] [--weak] [--no-lost]` | Andığı kod nottan sonra değişen (katman 1) ve andığı ad/dosya kodda kalmayan (katman 2, `KAYIP SEMBOL`) notları raporlar; `ctx close` da basar (salt okunur) |
| `ctx hook recall` | PostToolUse kancası: ajanın okuduğu/değiştirdiği dosyayı anan notları bağlama ekler |
| `ctx hook prompt` | UserPromptSubmit kancası: yalnız devam sorusunda ("nerede kalmıştık") `ctx recap` cevabını getirir, oturum başına bir kez; başka mesajda sessiz |
| `ctx hook sync` | Stop kancası: tur bitince, son gönderimden 10 dakika geçtiyse ortak hafızayı arka planda gönderir; beklemez, bir şey yazmaz |
| `ctx sync` | Ortak hafızayı diğer bilgisayarlarla eşitler; normalde kancalar kendiliğinden koşturur (SPEC "Ortak hafıza") |
| `ctx project` | `add-remote` başka depoyu projeye bağlar, `remove` projenin notlarını her bilgisayardan siler, `adopt` eski `.memory` klasörünün yerine bağ koyar |
| `ctx recap` | Devam sorusu cevabı: proje içinde önce projenin `CURRENT.md`'si, sonra kişisel kimlik paketi |
| `ctx rule "kural — gerekçe"` | Kişisel kurala ekler; `~/.claude/CLAUDE.md` importuyla her oturumda ve alt ajanda geçerli |
| `ctx preferences [--profile normal\\|ekonomik\\|manuel] [--index-budget N]` | Oturum bağlam tercihi: harita bütçesi + otomatik harita |

## Neden bu tasarım
**Kapanış disiplin değil mekanizmadır.** Kapanışta not yazmayı modelin hatırlaması
güvenilmez: kapanış tam da dikkatin ve bütçenin bittiği andır. `ctx hook flush`
transcript'i okuyup ham dökümü diske bırakır (model ÇAĞRILMAZ — kota yok, özyineleme
yok, her sağlayıcıda çalışır); bir sonraki oturumun `capture-check`'i onu yüzeye
çıkarır ve notu yine lider ajan yazar.

**Kapanan iş silinir, işaretlenmez.** İşaretli bırakılan madde iki maliyet üretir:
sonraki oturum onu okumak için token harcar ve iş listesinden aynı işi yeniden
alabilir. Neyin kapandığı git geçmişindedir. `ctx validate` bunu ölçer.

**Aramanın tetikleyicisi yoktur.** Ölçüldü: 21 notluk bir korpus koca bir oturum
boyunca hiç açılmadı, çünkü ajan aramayı çalıştırmayı düşünmedi. Bu yüzden
korpusun **haritası** (not başına tek satır) her oturuma yüklenir; ajan haritada
isabet görünce o notu açar. Harita notun kendisi değildir — "korpusu topluca
yükleme" yasağı bozulmaz.

**Karar muhakemede, disiplin tooling'de.** `ctx close` "şunu hafızaya yaz"
demez; "bu karar verilmeden oturum kapanmasın" der. *Durable bulgu yok* geçerli
bir karardır; karar vermemek geçersizdir.

**Kod hafızadan otoriterdir.** Hafıza canlı kodun yerine geçmez; `git log` ve
`git diff` ondan üstündür.

## Projeye özel her şey `<memory>/ctx.yaml`'da

Araç hiçbir projeye özel varsayım taşımaz:

```yaml
skip_dirs:     [gecis]                  # not sayılmayan ek dizinler
archive_index: gecis/legacy-index.md    # devralınan, KANONİK OLMAYAN indeks
pii_profiles:  [tr]                     # ülkeye özel PII desenleri (tr · us · de)
review_days:   90                       # gözden geçirme aralığı
```

Dosya yoksa güvenli varsayılan: yalnız `tasks/` + `sessions/` atlanır, yalnız
evrensel PII desenleri taranır (e-posta · IBAN · kart), 90 gün.

**PII kararı biçimle değil sağlamayla verilir** — kart için Luhn, IBAN için
ISO 7064 mod-97. Ölçüldü: salt biçime bakan desen `2024 2025 2026 2027`'yi kart
sanıyordu. Yanlış alarm veren kapı kapı değildir; `--no-verify` alışkanlığı
yaratır ve gerçek PII de geçer.

**Arama dile bağlı değildir** — Unicode NFKD + combining düşürme + `casefold()`.
`şablon`/`sablon`, `crèche`/`creche`, `Łódź`/`lodz` aynı anahtara düşer.
`.lower()` tek başına kullanılmaz: `"İ".lower()` iki karakter üretir
(`i` + U+0307) ve arama sessizce eşleşmez.

## Test

```sh
go test ./...              # hepsi: vektörler + komutlar (süreçsiz, milisaniyelik)
go test -count=1 ./...     # vektör değişikliğinden sonra (test önbelleği modül
                           # dışındaki JSON'u fark etmez)
```

Testler Go'dadır ve koşan binary'yi test eder (`cli.Env` enjeksiyonuyla tam
komut satırı dahil). Eskiden Python'da koşan diller-arası parite (`pytest`)
görevini tamamlayıp emekli oldu: taşınacak davranış kalmayınca hakeme gerek
kalmadı.

**Altın vektörler** (`tests/vectors/*.json`) davranışı **dilden bağımsız** tarif
eder: normalizasyon, skorlama (mutlak puanlarla), görünürlük, sağlama toplamları,
frontmatter. Go bunları doğrudan okur.

Her vaka bir `why` alanı taşır: vektör hangi arızayı ya da kararı kilitliyor.
Bir vaka değiştirilecekse önce o cümle okunur (bu zorunluluk da testli).

## Bilinen sınırlar

- Harita **O(N)** büyür (~115 karakter/not): ~150–200 nota kadar rahat, ötesinde
  hiyerarşik harita gerekir.
- `bootstrap` kancaları yalnız Claude Code'a kurar; diğer araçlar dosyadan okur
  (`AGENTS.md` bloğu) ama otomatik kurulumları yoktur.
- Çok yazarlı/ekip senaryosu tanımsız; genel katman tek kullanıcılıktır.
- Devam sorusu kancası Türkçe/İngilizce bilinen kalıpları tanır; gerisini model
  referans satırından okuyup `ctx recap` çalıştırarak karşılar.
- Codex'te kurallar `~/.codex/AGENTS.md`'ye **kopya** olarak gider (import yok);
  `ctx rule` kopyayı tazeler, elle düzenleme kaybolur.
- Keşif derinliği 1: daha derindeki yerleşimler ne uyarılır ne yazılır
  (`ctx doctor` yalnız komşuları tarar).

## Go geçişi — durum

Kaynaklar `go/` altında, `go.mod` **repo kökünde**. Kökte olmasının tek sebebi
`embed.go`: `go:embed` kendi dizininin dışına çıkamaz, `templates/` ise repo
kökünde duruyor (emekli Python sürümünden kalma yer). Modülü yukarı almak import yollarını
değiştirmedi ve şablonları taşıyan tek dosyalık bir binary kazandırdı — ikinci
bir şablon kopyası tutmak, bu aracın önlemek için var olduğu şeyin ta kendisi
olurdu.

**Her şey Go'da:** komutlar (`search` · `index` · `validate` · `doctor` ·
`close` · `init` · `migrate` · `bootstrap` · `preferences` · `self-update` …) ve
oturum kancaları (`ctx hook index` · `ctx hook capture-check` · `ctx hook flush`).
Go **kanoniktir**: değişiklik oraya yazılır, `go test ./...` güncellenir.
Python sürümü emekli (aşağıda).

### Tek giriş noktası: `bin/ctx`

Çağıran taraf detaya girmez: `bin/ctx` (ve Windows'ta `bin/ctx.bat`) canlı kurulumu, o
yoksa checkout'ta derlenmiş `bin/ctx.bin`'i (Windows'ta `bin/ctx.exe`) koşar. Canlı kurulum
varken `bootstrap` kancalara onun `ctx` yolunu yazar (Windows'ta küçük bir başlatıcı: yarıda ölen
güncellemeden sonra eski binary'yi koşar); `pre-commit` yolu her koşumda
kendisi çözer (canlı → `bin/ctx`), çünkü hafıza deposu makineler arasında gezer.

```sh
go build -o bin/ctx.bin ./go/cmd/ctx    # kurulumun parçası (Windows: bin/ctx.exe); binary repoda durmaz (gitignore)
```

**Kancayı KABUK üzerinden çalıştırmayan bir ana makine `ctx.exe`'yi doğrudan
çağırmalıdır.** Sarmalayıcı bir POSIX shell script'idir; Windows'ta kabuk
araya girmeden `CreateProcess` ile açılırsa `WinError 193 — geçerli bir Win32
uygulaması değil` verir, `.bat` ise `cmd.exe` ister. Ölçüldü 2026-08-28: Hermes
`on_session_end` kancası tam olarak buna düştü. Claude Code kancaları bash'ten
koştuğu için sarmalayıcıyı kullanmaya devam eder.

### Kancalar araçta

Eskiden `~/.claude/hooks/` altına iki Python script'i kopyalanırdı; ikisi de
ince sarmalayıcıydı (bir ctx komutu koş, çıktısını JSON zarfına koy) ve ayrı
birer kopya olarak bakım istiyordu. Artık kancalar aracın içinde ve
`settings.json` doğrudan sarmalayıcıyı çağırıyor. **Eski kayıtlar tanınıp
yerinde güncellenir** — tanınmasaydı aynı kanca her oturumda iki kez koşardı.
Geçiş için ilgili projede `ctx bootstrap --project <ad>` yeter (idempotent ve
yıkıcı değil; önce `--dry-run` ile bakılabilir).

Kancaların ilk kuralı **sessizlik**: her oturum başlangıcında koştukları için
hafıza kurulu olmayan bir projede tek bayt bile basmazlar ve asla sıfırdan
farklı bir kodla çıkmazlar.

Beş vektör grubunun tamamı Go'da geçiyor (`tests/vectors/*.json` — dilden
bağımsız davranış sözleşmesi).

```sh
go test ./...                          # vektörler + komutlar (kökten)
go build -o bin/ctx.bin ./go/cmd/ctx    # tek dosya binary, şablonlar gömülü (Windows: bin/ctx.exe)
```

> Vektör dosyalarını düzenledikten sonra `go test -count=1` — vektörler Go
> modülünün dışında yaşadığı için test önbelleği değişikliği fark etmez.

**Bitirme ölçütü karşılandı** (2026-08-13): iki sürüm aynı hafızada yan yana
koşuyor ve komutların tamamında **bayt bayt** aynı sonucu veriyordu — yalnız
çıktı değil, *yazdıkları da*. Kanıt `tests/test_parite.py` idi (gerçek korpus +
kenar durumlarını bilerek içeren sentetik hafızalar); parite görevini tamamlayıp
emekli oldu, davranış şimdi Go testlerinde kilitli (`go/.../*_test.go`).
Çıktı akımı da davranışın parçasıdır — manifest hatası **stdout**'a gider
(hook'lar çıktıyı oradan okur).

Parite çalışmasının asıl getirisi hata bulmak oldu: hepsi Python tarafında
düzeltildi:

 1. **`ctx doctor` çöküyordu** — hafızada en az bir yapısal hata varken
    `AttributeError`. Bulgu döngüsü manifest yolunu tutan değişkenin üzerine
    yazıyordu; temiz korpusta hiç görünmez. Regresyon o gün `test_dogrulama.py`'ye,
    bugün `validate_test.go`'ya kilitli.
 2. **`ctx migrate` satır sonlarını bozuyordu** — Windows'ta her notu CRLF'e
    çeviriyordu, yani "satır bazlı, gerisine dokunmaz" sözünün tersine tek
    satırlık değişiklik diff'te bütün dosya olarak görünüyordu. İki hata üst
    üste binmişti: `read_text` gerçek satır sonunu gizliyor, `write_text` metin
    modunda yazıyordu. Regresyon bugün `migrate_test.go`'da.
3. **`capture-log.jsonl`** iki dilde farklı boşlukla yazılıyordu; Python'un
   `json.dumps` biçimi kanonik oldu.

4. **Kanca hafızasız projede 2 ile çıkıyordu** — `SystemExit`, `Exception`ın
   altında olmadığı için `komut_hook`un koruması onu kaçırıyordu ve harness
   açısından bu "kanca patladı" demek. Kancanın ilk kuralı buydu ve ihlal
   ediliyordu.

**Python emekli edildi:** `bin/ctx.py` silindi, parite testleri görevini tamamlayıp
kaldırıldı, davranış Go testlerinde kilitli. Sarmalayıcı binary yoksa temiz hata verir.
