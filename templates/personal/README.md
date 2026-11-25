# Kişisel hafıza — genel katman (agent-context)

Bu depo kullanıcının **her oturumda görünen** kişisel hafızasıdır: kim olduğu, nasıl
çalışmak istediği, makinesi, proje dışı işleri. Proje bilgisi buraya YAZILMAZ —
projenin kendi hafızasına (`<proje>/.memory`) gider. Standart: `~/.agent-context/SPEC.md`
("Genel katman").

🔴 **TALİMATSIZ COMMIT VE PUSH YASAK.** Dosyalar hazırlanır, `git diff` gösterilir,
karar kullanıcınındır.

## Kimlik paketi — `profil/`

Proje dışı oturumun başında ve her yerde devam sorusunda (`ctx recap`) Kimlik,
son kartlar ve Konular bütçeyle gelir; Kurallar her oturumda `~/.claude/CLAUDE.md`
üzerinden yüklenir. Not değildirler (haritada görünmezler).

| Dosya | Ne | Nasıl yazılır |
|---|---|---|
| `Kimlik.md` | Kim, nasıl hitap edilir, ne iş yapar, nasıl bir yardımcı ister | Yalnız kullanıcının açıkça söylediği, kalıcı bilgi. Uydurma yok. |
| `Kurallar.md` | Düzeltmelerden çıkan kurallar | `ctx rule "kural — gerekçe"`. `~/.claude/CLAUDE.md` bu dosyayı import eder: her oturumda ve alt ajanlarda geçerli. Projeye özel kural projenin hafızasına. |
| `Son-Oturum.md` | Oturum devir kartları | Kapanış kancası (`ctx hook flush`) yazar: yer, proje, HEAD, ilk ve son istek. En yeni en üstte, en çok 5 kart. Elle yazılmaz. |
| `Konular.md` | Süren konular | `### Konu` + `**Durum:**` + `**Sonraki adım:**`. Yerinde güncellenir; tarihli paragraf eklenmez. Biten konu silinir. |

Kanca `simdi=` ve `oturum=` verir: tarih oradan alınır, tahmin edilmez.

## Notlar

Klasörler ve frontmatter proje hafızasıyla aynıdır (`facts/` nasıl çalışıyor,
`decisions/` neden, `pitfalls/` ne ısırdı). Makine dosyası anan not yolu backtick
içinde TAM yazar (`~/.zshrc`, `/etc/...`): dosyaya dokunulunca not kendiliğinden gelir.

- `visibility: private` → not otomatik bağlama (harita, hatırlatma) girmez; yalnız
  açık `ctx search` bulur.
- Kişi notu: kullanıcının **söylediği** (`## Beyan`, tarihli) ile ajanın **çıkardığı**
  (`## Çıkarım`, doğrulanmamış) ayrı bölümlerde. Çıkarım beyan gibi yazılmaz.
- Secret/parola/kimlik numarası asla girmez (`ctx validate --full`, pre-commit).
