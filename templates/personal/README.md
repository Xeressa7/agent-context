# Kişisel hafıza — genel katman (agent-context)

Bu depo kullanıcının **her oturumda görünen** kişisel hafızasıdır: kim olduğu, nasıl
çalışmak istediği, makinesi, proje dışı işleri. Proje bilgisi buraya YAZILMAZ —
projenin kendi hafızasına (`<proje>/.memory`) gider. Standart: `~/.agent-context/SPEC.md`
("Genel katman").

🔴 **TALİMATSIZ COMMIT VE PUSH YASAK.** Dosyalar hazırlanır, `git diff` gösterilir,
karar kullanıcınındır.

## Kimlik paketi — `profil/`

Her oturumun başında (ve "nerede kalmıştık / beni hatırlıyor musun" gibi sorularda)
kanca bu dört dosyayı bütçeyle enjekte eder. Not değildirler (haritada görünmezler);
ajan onları **yerinde düzenler**.

| Dosya | Ne | Nasıl yazılır |
|---|---|---|
| `Kimlik.md` | Kim, nasıl hitap edilir, ne iş yapar, nasıl bir yardımcı ister | Yalnız kullanıcının açıkça söylediği, kalıcı bilgi. Uydurma yok. |
| `Kurallar.md` | Düzeltmelerden çıkan kurallar | Kullanıcı bir şeyi düzeltince HEMEN tek satır + tek cümle gerekçe. Projeye özel kural: satır başına `[kapsam: <proje>]` — yalnız o projede görünür. |
| `Son-Oturum.md` | Oturum devir kartları | En yeni kart EN ÜSTE: `## YYYY-AA-GG SS:DD · etiket · <oturum>`. Ajan yalnız KENDİ kartını yazar/yeniden yazar; en çok 5 kart, eskisi silinir. |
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
