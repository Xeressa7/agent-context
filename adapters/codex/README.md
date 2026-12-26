# Codex CLI adaptörü (`adapters/codex/`)

Go `ctx` CLI'sini Codex CLI hook'ları üzerinden çağıran ince bir köprü.
Codex'in kendi oturum/sohbet deposunu değiştirmez; yalnız `ctx` çıktısını ek
bağlam olarak verir. Model çağrısı yapmaz, Python standart kütüphanesi dışında
bağımlılık istemez, dosya yazmaz ve log tutmaz.

Resmi sözleşme: https://developers.openai.com/codex/hooks/

## Ne yapar

| Codex hook | `ctx` çağrısı | Davranış |
|---|---|---|
| `SessionStart` (`startup\|resume\|clear\|compact\|fork`) | `ctx hook index --repo <session cwd>` | Haritayı tek JSON `hookSpecificOutput.additionalContext` olarak (en fazla 9000 karakter) ekler. `source` ctx'e aynen iletilir; `resume` cevabını ctx'in kendisi susturur. |
| `PostToolUse` (matcher `Edit\|Write`) | `ctx hook recall --repo <session cwd>` | Codex `tool_input.command` içinde gerçek `apply_patch` başlıklarından çıkan güvenli repo içi dosya yolları için her dosyaya bir kez recall çağırır; sonuçları tek JSON `additionalContext` içinde birleştirir (en fazla 4000 karakter). |

`PostToolUse` girdisinde `tool_name` kanonik olarak `apply_patch` gelir;
`hooks.json` matcher'ı resmi belgedeki `Edit|Write` takma adlarını kullanır.
Köprü yalnız `*** Begin Patch` / `*** End Patch` bloğu içindeki gerçek
`*** Add File:`, `*** Update File:`, `*** Delete File:` ve `*** Move to:`
başlıklarını okur; eklenen/silinen satır içindeki metinleri başlık saymaz.

## Kurulum

Kullanıcı düzeyi (kopyalanabilir dosyalar):

```sh
mkdir -p ~/.codex/hooks
install -m 755 adapters/codex/agent_context.py ~/.codex/hooks/agent_context.py
install -m 644 adapters/codex/hooks.json ~/.codex/hooks.json
```

`~/.codex/hooks.json` yerine `$CODEX_HOME/hooks.json` kullanılabilir. `ctx`
ikilisi **mutlak** ve çalıştırılabilir olarak `~/.local/bin/ctx` altında
bulunmalıdır; başka yerdeyse oraya sembolik bağlantı verin. Köprü `PATH`'i
hiç taramaz:

```sh
ln -s ~/.local/share/agent-memory/bin/ctx ~/.local/bin/ctx   # canlı kurulum (`ctx install`)
```

Proje düzeyi için `hooks.json` dosyasını `.codex/hooks.json`, köprüyü
`.codex/hooks/agent_context.py` altına koyun ve komutu git kökünden çözün
(Codex alt dizinden başlatılabilir):

```json
"command": "python3 \"$(git rev-parse --show-toplevel)/.codex/hooks/agent_context.py\""
```

Bir katmanda hem `hooks.json` hem `config.toml` `[hooks]` kullanmayın; Codex
ikisini de yükleyip aynı komutu iki kez çalıştırabilir.

### `/hooks` güven onayı

Yönetilen olmayan hook'lar çalışmadan önce Codex tarafından incelenip
**güvenilir** olarak işaretlenmelidir. Codex güveni hook tanımının hash'ine
bağlar; hook değişince yeniden inceleme istenir ve onaylanana kadar atlanır.

1. Codex'i başlatın; hook'lar inceleme bekliyorsa başlangıçta bir uyarı
   görürsünüz.
2. `/hooks` komutunu açın; kaynakları ve yeni/değişmiş hook tanımlarını
   inceleyin.
3. `SessionStart` ve `PostToolUse` handler'larının ikisini de onaylayın
   (gerekirse ayrı ayrı etkinleştirin).
4. Tek seferlik otomasyon dışında `--dangerously-bypass-hook-trust`
   kullanmayın; bu bayrak incelemeyi atlar.

Proje düzeyi `.codex/hooks.json` yalnız güvenilen proje katmanlarından
yüklenir (resmi belge). Kullanıcı düzeyi hook'lar güvenilmeyen projelerde de
yüklenebilir; bu yüzden komutun ve köprünün dosya izinlerini siz kontrol edin.

## Güvenlik ve sınırlar

- **Güvenilir `ctx`, kabuk yok:** `ctx` yalnız `~/.local/bin/ctx` mutlak
  yolundan, çalıştırılabilir dosya olarak çözülür; `PATH` taranmaz. Çağrılar
  `subprocess.run([...], shell=False)` iledir.
- **Oturum cwd'si:** Dizin stdin JSON'undaki `cwd` alanından alınır; mutlak,
  var olan bir dizin olmalıdır. Boş/göreli/kayıp dizinde `ctx` hiç çağrılmaz;
  hook sürecinin cwd'sine düşülmez.
- **Süre ve boyut bütçesi:** `ctx` çağrısı başına 5 sn, hook başına toplam
  6 sn; stdin en fazla 4 MiB, tek `ctx` çıktısı 200 KB. Harita 9000, birleşik
  recall 4000 karaktere kırpılır (kesilme açıkça işaretlenir). Patch başına
  en fazla 8 yol, yol başına 512 karakter işlenir.
- **Güvenli yollar:** Mutlak yollar, `..` içeren yollar, ters bölü, kontrol
  karakterleri, repo dışına çıkan sembolik bağlantılar ve çok uzun yollar
  atlanır. Yollar tekilleştirilir; yalnız repo içinde kalan dosyalar recall
  edilir.
- **Gizlilik:** `ctx`'e yalnız `session_id`, `cwd`, `source` ve dosya yolu
  gider. Kullanıcı mesajı, patch/kod içeriği, `tool_response`,
  `transcript_path` ve model adı stdin/argv'ye yazılmaz, dosyaya
  kaydedilmez. Köprü dosya yazmaz, log tutmaz, ağa çıkmaz.
- **Güvenli başarısızlık:** Eksik `ctx`, zaman aşımı, sıfır olmayan çıkış,
  bozuk JSON, yanlış olay zarfı, aşırı çıktı veya bozuk stdin sessizce yok
  sayılır; çıkış kodu her durumda 0'dır.
- **Bağlanmayanlar:** `SessionEnd` ve `PreCompact` ham döküm `flush`
  kancası bilinçli olarak **bağlı değildir** (`ctx hook flush` çalıştırılmaz,
  `sessions/.pending/` yazılmaz). `UserPromptSubmit`, `Stop`,
  `ctx hook prompt` ve `capture-check` de bağlı değildir. Harness'sız
  tüketiciler için `AGENTS.md` içindeki `ctx:index` bloğu yerinde kalır.

## Testler

Testler yerel ve geçicidir; canlı `~/.codex` ayarına, kişisel hafızaya veya
kuruluma dokunmaz. Sahte `ctx` argv/stdin kaydeder; ayrıca Go ikilisi geçici
dizine `GOMAXPROCS=1 go build -p 1` ile derlenip geçici `HOME`, `CTX_GLOBAL=off`
ve fixture hafıza ile gerçek `ctx` entegrasyonu sınanır.

```sh
python3 tests/test_codex_adapter.py
```
