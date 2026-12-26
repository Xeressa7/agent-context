## Hafıza

Canonical ürün hafızası: `.memory` (Git + Markdown; ayrıntı: oradaki README).
Bu repo için retrieval filtresi **product + current**. Göreve başlamadan görev
kavramları/dosya yolları ile orada ara (`ctx search` varsa onu kullan, yoksa rg);
bütün korpusu asla yükleme. Harness-native hafızalar (ajan/editör gömülü hafızası)
canonical DEĞİLDİR. Alt ajanlara ilgili notlar prompt'a gömülerek verilir —
ajanın gönüllü aramasına güvenilmez.

Hafıza canlı kodun yerine geçmez: `git log` ve `git diff` her ikisinden de otoriterdir.
Oturum sonunda capture kararı ver: kalıcı bulgu varsa nota yazıp `ctx close --note <yol>`,
yoksa `ctx close --none "<gerekçe>"` — karar vermemek geçersizdir.

<!-- ctx:index:basla -->
### Hafıza haritası — agent-context · kapsam: current · 9 not

Bu bir **harita**, notun kendisi değil: ilgili satırı görünce **o notu aç**. Hedefli arama `ctx search "<sorgu>"`; bütün korpusu topluca yükleme.
Açık işler `.memory/tasks/OPEN.md` · oturum devamı `.memory/sessions/CURRENT.md`.

**facts/**
- `ajan-talimat-dosyalari.md` — AGENTS.md/CLAUDE.md'ye ne girer: modelin koddan çıkaramadığı ve ihlal ettiği kurallar; araç…
- `buyuk-proje-hafizasi.md` — 349 notta başlangıç haritası 166 etkin tuzağı dışarıda bırakıyor. Bilgiyi silmeden erişim…
- `hafiza-sistemleri-karsilastirmasi.md` — Basic Memory, mem0, claude-mem, Letta, Graphiti, Serena, Cline, Cursor, Codex ve Claude Code…
- `ikinci-beyin-arastirmasi.md` — Aralık 2026 taraması ve yapIT gerçek mesaj ölçümü. En yakın rakip ai-memory; bizim zayıf…
- `saha-gozlemleri.md` — yapit'te tek bir gerçek iş oturumunda hafızanın hangi parçasının iş gördüğü; arama gürültüsü,…

**decisions/**
- `calisma-kulturu.md` — İyi sonuçları ve düzeltilmiş hataları yeni projeye kısa, koşullu deneyimler olarak taşı.…
- `dogal-hafiza.md` — Hafıza komut olarak değil arka planda çalışır; kurulum, senkron, güncelleme ve kişisel öğrenme…
- `genel-katman.md` — Proje hafızasına ek olarak config ile bulunan tek bir genel katman (~/.memory, kind:…
- `hatirlatma-tetigi.md` — Notları bağlama otomatik getiren kanca kullanıcı mesajıyla değil ajanın dokunduğu dosyayla…
<!-- ctx:index:bitir -->
