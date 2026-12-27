# Hermes Agent adaptörü (`adapters/hermes/`)

Go `ctx` CLI'sini Hermes Agent plugin hook'ları üzerinden çağıran ince bir
köprü. Hermes'in kendi hafıza/oturum deposunu değiştirmez; yalnız `ctx`
komutlarının çıktısını bağlama ekler. Model çağrısı yapmaz, Python standart
kütüphanesi dışında bağımlılık istemez.

## Ne yapar

| Hermes hook | `ctx` çağrısı | Davranış |
|---|---|---|
| `pre_llm_call` | `ctx hook index --repo <oturum cwd>` | Oturumun **ilk turunda bir kez**, `< 9000` karakter haritayı `{"context": ...}` ile kullanıcı mesajına enjekte eder. |
| `pre_llm_call` (kurallar) | — (dosya okur) | `~/.memory/profil/Kurallar.md` (ya da `rules_file`) varsa ilk tura **önce o** eklenir (`< 6000` karakter). Claude Code'daki `~/.claude/CLAUDE.md` importunun karşılığıdır; `inject_rules: false` kapatır. |
| `pre_llm_call` (alt ajan) | yalnız kurallar | `platform == "subagent"` ise harita enjekte edilmez, yalnızca kurallar verilir (harita liderin aracı; her çocuğa ~9k maliyet olurdu). |
| `pre_llm_call` (capture-check) | `ctx hook capture-check --repo <oturum cwd>` | **Varsayılan kapalı.** `capture_check: true` ise ilk tura, karar verilmeden kapanan önceki oturumun uyarısı eklenir (`< 2000` karakter). |
| `transform_tool_result` | `ctx hook recall --repo <oturum cwd>` | `read_file`, `write_file`, `patch` sonucuna, dosyayı anan not listesini (`< 4000` karakter) ekler. Düz metin sonuca `\n\n` ile eklenir; JSON nesne sonucunun mevcut alanları korunup `agent_context` alanına yazılır. |
| `on_session_finalize` | `ctx hook flush --tool hermes --reason sessionend --repo <oturum cwd>` | **Varsayılan kapalı.** `flush_on_finalize: true` ise oturum kapanışında ham döküm devrini çalıştırır. |

## Doğrulanan Hermes hook/API imzaları

Kurulu Hermes kaynakları (v1.0.8, `2026.9.24`, `~/.hermes/hermes-agent`) ve
resmi plugin-hooks belgesiyle doğrulandı:

- `hermes_cli/plugins.py` → `VALID_HOOKS`: `pre_llm_call`,
  `transform_tool_result`, `on_session_finalize` geçerli; `provides_hooks`
  kayıtla birebir aynı olmalı ve callback'ler `**kwargs` kabul etmeli
  (`hermes_cli/plugin_dev.py`).
- `agent/turn_context.py` → `pre_llm_call` her turda; `is_first_turn`,
  `session_id`, `user_message`, `conversation_history` vb. alır. Dönüş
  `{"context": "..."}` veya `str` ise kullanıcı mesajına eklenir; `None`
  değişiklik yok.
- `tools/calls.py` → `transform_tool_result`, `post_tool_call`'ten sonra
  çalışır; ilk string dönüşü aracın sonucunu değiştirir, `None` değiştirmez.
  `post_tool_call` yalnız gözlemcidir; dönüşü yok sayılır.
- `hermes_cli/lifecycle.py` → `on_session_finalize` gerçek oturum kapanışıdır
  (`session_id`, `platform`). `on_session_end` ise **her turun sonunda**
  çalışan gözlemcidir; oturum kapanışı değildir.
- CWD: `PluginContext.session_cwd()` (klasik CLI'da başlangıç dizini, gateway
  oturumunda oturumun kayıtlı dizini). Gateway sürecinin kendi cwd'si
  kullanılmaz.
- `on_session_start` yalnız gözlemcidir; bağlam enjekte edemez.

## Desteklenmeyen / bilinçli bağlanmayan olaylar

- **`SessionStart` (Claude Code adı):** Hermes plugin hook'u olarak yok.
  `on_session_start` gözlemci olduğu için harita `pre_llm_call` + ilk tur ile
  bir kez enjekte edilir.
- **`PostToolUse` (Claude Code adı):** Yok. `post_tool_call` dönüşü yok
  sayıldığından recall `transform_tool_result` ile sonuca eklenir.
- **`UserPromptSubmit` / `ctx hook prompt`:** Hermes'te kullanıcı mesajı
  gönderimi hook'u yok; `pre_llm_call` `user_message` taşısa da bu adaptör
  gizlilik ve maliyet nedeniyle kullanıcı metnini `ctx`'e göndermez. Devam
  sorusu kancası bağlanmadı.
- **`PreCompact`:** Yok; `post_compaction` yalnız sıkıştırma sonrası
  gözlemcidir, öncesinde ham döküm alamaz.
- **`on_session_end`:** Adına rağmen tur sonudur; flush buraya bağlanmadı.
- **`ctx hook capture-check`:** Bağlı, ama **varsayılan kapalı** (`capture_check:
  true` ile açılır); ilk tura eklenir, ayrı bir olay gerektirmez.
- **Diğer dosya araçları:** `search_files` ve `skill_manage` recall tetiklemez;
  yalnız `read_file`, `write_file`, `patch` bağlıdır.

## Sonuç biçimi ve V4A `patch`

- **Düz metin sonuç:** recall metni sonucun sonuna `\n\n` ile eklenir.
- **JSON nesne sonucu:** mevcut alanlar (türleri ve değerleriyle) korunur;
  recall ayrı bir `agent_context` alanına yazılır. Sonuçta zaten
  `agent_context` varsa üzerine yazılmaz ve sonuç değiştirilmez.
- **JSON dizi/skaler sonuçlar:** değiştirilmez; `ctx` çağrılmaz ve hook
  `None` döner. `ctx` hata verirse ya da zarf bozuksa sonuç yine değişmez.
- **V4A `patch`:** `patch` aracında `args.patch` içindeki
  `*** Begin Patch` / `*** End Patch` bloğunda geçen gerçek `Add File`,
  `Update File`, `Delete File` ve `Move to` başlıklarından çoklu yol çıkarılır.
  Her güvenli depo-içi dosya için ayrı `ctx hook recall` çağrılır ve notlar
  tek recall metninde birleştirilir. Blok dışı satırlar, `+`/`-`/boşlukla
  başlayan sahte başlıklar yok sayılır. Mutlak yollar, `~`, `..`, ters
  bölü, kontrol karakterleri, 512 karakterden uzun yollar ve depo dışına
  çıkan sembolik bağlantılar atlanır. En fazla 8 dosya, tüm çağrılar için
  ortak 6 sn toplam bütçe ve 4000 karakterlik ortak recall sınırı uygulanır.
  `args.patch` yoksa eski `args.path` davranışı korunur.

## Kurulum

Direktörü Hermes plugin dizinine kopyalayın (veya geliştirme için sembolik
bağlantı verin) ve etkinleştirin:

```sh
cp -r adapters/hermes ~/.hermes/plugins/agent-context
hermes plugins enable agent-context
```

Geliştirme için:

```sh
ln -s "$PWD/adapters/hermes" "$HOME/.hermes/plugins/agent-context"
```

Plugin'ler varsayılan olarak kapalıdır; `hermes plugins enable agent-context`
açık izin adımıdır. Gateway çalışıyorsa değişiklik sonrası yeniden başlatın
(`hermes gateway restart`).

Ayarlar (`plugin.yaml` `config_schema`; canlı `config.yaml` elle düzenlenmez):

```sh
hermes plugins config agent-context
```

- `ctx_bin` (`str`, boş): `ctx` ikilisinin **mutlak** yolu. Boşsa
  `~/.local/bin/ctx` kullanılır. `PATH` hiçbir zaman taranmaz. Boş olmayan
  açık bir `ctx_bin` değeri göreli, eksik ya da çalıştırılamazsa hook sessizce
  atlanır; canlı varsayılan `~/.local/bin/ctx`'e **geri dönmez**.
- `flush_on_finalize` (`bool`, varsayılan `false`): `true` iken
  `on_session_finalize` üzerinden `ctx hook flush --tool hermes` çalıştırılır.
  Bu, `ctx` tarafında `hermes sessions export --redact` ile ham oturum
  dökümünü `sessions/.pending/` altına yazar; **varsayılan kapalıdır** ve
  açıkça istenmeden çalışmaz.
- `inject_rules` (`bool`, varsayılan `true`): `~/.memory/profil/Kurallar.md`
  (ya da `rules_file`) ilk tura eklenir. Dosya yoksa hiçbir şey olmaz.
- `rules_file` (`str`, boş): kurallar dosyasının **mutlak** yolu; boşsa
  `~/.memory/profil/Kurallar.md`. Göreli bir değer yok sayılır.
- `capture_check` (`bool`, varsayılan `false`): `true` iken ilk turda
  `ctx hook capture-check` çalıştırılır ve çıktısı bağlama eklenir.

## Güvenlik ve sınırlar

- **Kabuk yok, PATH yok:** `subprocess.run([...], shell=False)` ile doğrudan
  çalıştırılır; `ctx` yolu mutlak ve çalıştırılabilir dosya olmalıdır.
- **Zaman aşımı:** index/recall `5 sn`, flush `30 sn`; çoklu V4A `patch`
  recall'ları ortak `6 sn` toplam bütçeyle sınırlıdır. Zaman aşımı, sıfır
  olmayan çıkış, bozuk JSON, yanlış zarf veya eksik `ctx` **sessizce** yok
  sayılır; Hermes oturumu/tool çağrısı devam eder.
- **Yanlış cwd yok:** Yalnız `ctx.session_cwd()` kullanılır. Boş, göreli ya da
  var olmayan dizin gelirse `ctx` hiç çağrılmaz; süreç cwd'sine düşülmez.
- **Kişisel veri sızmaz:** `ctx`'e yalnız `session_id`, `task_id` (recall'da
  `agent_id`), oturum cwd'si, `source` ve dokunulan dosya yolu gider. Kullanıcı
  mesajı, konuşma geçmişi ve tool sonucu stdin/argv'ye yazılmaz; plugin log
  tutmaz, dosya yazmaz.
- **Bütçe:** Harita oturum başına bir kez ve en fazla 9000 karakter; kurallar
  en fazla 6000; capture-check uyarısı en fazla 2000; recall sonuca en fazla
  4000 karakter ekler; tek `ctx` çıktısı 200 KB'ı geçerse yok sayılır. V4A
  `patch` en fazla 8 dosya yolu işler; yinelenen yollar tekilleş-
  tirilir. Görülen oturum kümesi bellekte 512 ile sınırlıdır.
- **Bilinen sınırlar:** `transform_tool_result` Hermes'te ilk string dönüşü
  kullanır; başka bir plugin de string döndürürse recall sonucu seçilmeyebilir.
  Özet/compact veya resume sonrası harita yeniden enjekte edilmez
  (`is_first_turn` yalnız yeni oturumun ilk turudur). `ctx hook prompt` ve
  `capture-check` bağlı değildir. Flush açıkken `ctx`, `hermes sessions
  export` için `PATH`'teki `hermes`'i arar; bulamazsa sessizce çıkar.

## Testler

Testler yerel ve geçicidir; canlı ayar, eklenti, kişisel hafıza veya kurulum
değiştirmez. Sahte `ctx` argv/stdin kaydeder; JSON nesne/dizi/skaler sonuçları,
V4A çoklu dosya patch'lerini, güvenli yol elemesini, süre/çıktı bütçesini ve
açık `ctx_bin` geri dönüş yasağını sınar. Ayrıca Go binary'si geçici dizine
derlenip `CTX_GLOBAL=off` + geçici `HOME`/`XDG_CONFIG_HOME` ile gerçek `ctx`
entegrasyonu sınanır.

```sh
python3 tests/test_hermes_adapter.py
```
