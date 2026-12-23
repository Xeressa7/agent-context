#!/usr/bin/env python3
"""Sahte çıktı ve sahte binary ile eval_recall birim testleri.

Testler yerel hafıza verisi ve canlı ctx binary'si kullanmaz.
"""
import json
import os
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))

import eval_recall as er  # noqa: E402


PROJECT_HITS = (
    "facts/bas.md · evrensel · [baslik+etiket] · Ilk aciklama\n"
    "facts/ikinci.md · evrensel · [govde] · 2/3 · Ikinci aciklama\n"
    "facts/ucuncu.md · evrensel · [baslik] · Bos aciklama · ek\n"
)


class ParseTests(unittest.TestCase):
    def test_proje_cikti_satirlarini_parse_eder(self):
        hits = er.parse_search_output(PROJECT_HITS)
        self.assertEqual(
            hits,
            ["facts/bas.md", "facts/ikinci.md", "facts/ucuncu.md"],
        )

    def test_genel_onek_cikti_satirini_parse_eder(self):
        hits = er.parse_search_output(
            "~/.memory/facts/kimlik.md · evrensel · [title] · Kimlik\n"
        )
        self.assertEqual(hits, ["~/.memory/facts/kimlik.md"])

    def test_bos_aciklamali_satir_bozuk_sayilmaz(self):
        hits = er.parse_search_output(
            "facts/bos.md · evrensel · [title] · \n"
        )
        self.assertEqual(hits, ["facts/bos.md"])

    def test_eslesme_yok_sifir_isabet(self):
        self.assertEqual(er.parse_search_output("(eslesme yok)\n"), [])

    def test_tasma_satiri_ilk_uc_isabeti_korur(self):
        out = PROJECT_HITS + '(+4 sonuç daha — "--top N" ile artır)\n'
        self.assertEqual(len(er.parse_search_output(out)), 3)

    def test_eski_arsiv_bolumu_isabet_sayilmaz(self):
        out = (
            "(eslesme yok)\n"
            "\n"
            "--- eski arşiv (gecis/legacy.md) ---\n"
            "[eski arşiv] eski bir satir\n"
            "(+2 eski arşiv sonucu daha)\n"
        )
        self.assertEqual(er.parse_search_output(out), [])

    def test_katman_ipucu_satiri_yok_sayilmaz(self):
        out = "(eslesme yok)\n(kisisel katmanda aramak icin: --layer genel)\n"
        self.assertEqual(er.parse_search_output(out), [])

    def test_yalniz_ipucu_satiri_eksik_sonuc_error(self):
        with self.assertRaises(er.SearchOutputError):
            er.parse_search_output(
                "(kisisel katmanda aramak icin: --layer genel)\n"
            )

    def test_yalniz_arsiv_basligi_eksik_sonuc_error(self):
        with self.assertRaises(er.SearchOutputError):
            er.parse_search_output("--- eski arşiv (gecis/legacy.md) ---\n")

    def test_no_match_ve_sonucsuz_arsiv_basligi_error(self):
        with self.assertRaises(er.SearchOutputError):
            er.parse_search_output(
                "(eslesme yok)\n\n--- eski arşiv (gecis/legacy.md) ---\n"
            )

    def test_crlf_ve_bos_satirlar_kabul_edilir(self):
        out = "\r\n" + PROJECT_HITS.replace("\n", "\r\n") + "\r\n"
        self.assertEqual(len(er.parse_search_output(out)), 3)

    def test_hata_satiri_istisna_atar(self):
        with self.assertRaises(er.SearchOutputError):
            er.parse_search_output("HATA: hafiza okunamadi.\n")

    def test_bos_cikti_bozuk_sayilir(self):
        with self.assertRaises(er.SearchOutputError):
            er.parse_search_output("")
        with self.assertRaises(er.SearchOutputError):
            er.parse_search_output("\n  \n")

    def test_tanimsiz_satir_bozuk_cikti(self):
        with self.assertRaises(er.SearchOutputError):
            er.parse_search_output("bu bir arama satiri degil\n")

    def test_yarim_isabet_satiri_bozuk_cikti(self):
        with self.assertRaises(er.SearchOutputError):
            er.parse_search_output("facts/yarim.md · evrensel\n")

    def test_ucten_fazla_isabet_bozuk_cikti(self):
        out = PROJECT_HITS + "facts/dorduncu.md · evrensel · [title] · x\n"
        with self.assertRaises(er.SearchOutputError):
            er.parse_search_output(out)

    def test_tasma_ile_uc_isabet_uyusmazsa_bozuk(self):
        out = (
            "facts/bir.md · evrensel · [title] · x\n"
            "facts/iki.md · evrensel · [title] · y\n"
            '(+4 sonuç daha — "--top N" ile artır)\n'
        )
        with self.assertRaises(er.SearchOutputError):
            er.parse_search_output(out)

    def test_eslesme_yok_ve_isabet_celiskili(self):
        out = "(eslesme yok)\nfacts/bir.md · evrensel · [title] · x\n"
        with self.assertRaises(er.SearchOutputError):
            er.parse_search_output(out)


class RankTests(unittest.TestCase):
    def test_genel_oneki_soyulur_ve_sirali_eslesir(self):
        rank, wrong = er.rank_expected(
            ["~/.memory/facts/baska.md", "~/.memory/facts/x.md"],
            "genel",
            "facts/x.md",
        )
        self.assertEqual((rank, wrong), (2, 0))

    def test_proje_yolu_goreli_karsilastirilir(self):
        rank, wrong = er.rank_expected(
            ["facts/a.md", "facts/x.md"], "proje", "facts/x.md"
        )
        self.assertEqual((rank, wrong), (2, 0))

    def test_genel_katmanda_oneksiz_yol_yanlis_katman_sayilir(self):
        rank, wrong = er.rank_expected(["facts/x.md"], "genel", "facts/x.md")
        self.assertEqual((rank, wrong), (None, 1))

    def test_proje_katmanda_genel_yol_yanlis_katman_sayilir(self):
        rank, wrong = er.rank_expected(
            ["~/.memory/facts/x.md"], "proje", "facts/x.md"
        )
        self.assertEqual((rank, wrong), (None, 1))

    def test_yanlis_katman_isabeti_eslesme_sayilmaz(self):
        rank, wrong = er.rank_expected(
            ["facts/x.md", "~/.memory/facts/x.md"], "genel", "facts/x.md"
        )
        # Ilk satir oneksiz oldugu icin eslesmez; ikinci satir dogru.
        self.assertEqual((rank, wrong), (2, 1))

    def test_proje_katmaninda_mutlak_yol_bozuk_cikti(self):
        with self.assertRaises(er.SearchOutputError):
            er.rank_expected(["/abs/facts/x.md"], "proje", "facts/x.md")

    def test_isabet_yoksa_null_ve_sifir_yanlis_katman(self):
        rank, wrong = er.rank_expected([], "proje", "facts/x.md")
        self.assertEqual((rank, wrong), (None, 0))

    def test_ozel_genel_onek_ile_yol_eslesir(self):
        rank, wrong = er.rank_expected(
            ["~/bellek/facts/x.md"],
            "genel",
            "facts/x.md",
            global_prefix="~/bellek/",
        )
        self.assertEqual((rank, wrong), (1, 0))

    def test_ozel_genel_onek_egik_cizgisiz_soyulur(self):
        rank, wrong = er.rank_expected(
            ["~/bellek/facts/a.md", "~/bellek/facts/x.md"],
            "genel",
            "facts/x.md",
            global_prefix="~/bellek",
        )
        self.assertEqual((rank, wrong), (2, 0))

    def test_ozel_onek_disi_genel_yol_yanlis_katman(self):
        rank, wrong = er.rank_expected(
            ["~/.memory/facts/x.md"],
            "genel",
            "facts/x.md",
            global_prefix="~/bellek/",
        )
        self.assertEqual((rank, wrong), (None, 1))

    def test_guvensiz_genel_onek_reddedilir(self):
        for bad in ("", "bellek/", "~bellek/", "~/../x/", "/"):
            with self.assertRaises(ValueError):
                er.rank_expected(
                    [], "genel", "facts/x.md", global_prefix=bad
                )


class LabelTests(unittest.TestCase):
    def test_gecerli_etiket_listesi(self):
        labels = er.parse_labels(json.dumps([
            {
                "repo": "/tmp/ornek-proje",
                "layer": "proje",
                "query": "sentetik sorgu",
                "expected": "facts/x.md",
            },
            {
                "repo": "/tmp/ornek-proje",
                "layer": "genel",
                "query": "baska sorgu",
                "expected": "facts/y.md",
            },
        ]))
        self.assertEqual(len(labels), 2)
        self.assertEqual(labels[0].layer, "proje")
        self.assertEqual(labels[1].expected, "facts/y.md")

    def test_gecersiz_etiketler_generic_hata_verir(self):
        base = {
            "repo": "/tmp/ornek-proje",
            "layer": "proje",
            "query": "gizli sorgu",
            "expected": "facts/x.md",
        }
        cases = [
            [{"repo": "goreli/yol"}],
            [dict(base, layer="project")],
            [dict(base, query="   ")],
            [dict(base, expected="/abs/facts/x.md")],
            [dict(base, expected="~/.memory/facts/x.md")],
            {"repo": "/tmp/ornek-proje"},
            "liste degil",
        ]
        for bad in cases:
            with self.assertRaises(er.LabelError) as ctx:
                er.parse_labels(json.dumps(bad))
            self.assertNotIn("gizli sorgu", str(ctx.exception))
            self.assertNotIn("ornek-proje", str(ctx.exception))

    def test_bozuk_json_generic_hata(self):
        with self.assertRaises(er.LabelError):
            er.parse_labels("{bozuk")


class EvaluateTests(unittest.TestCase):
    def _labels(self):
        return [
            er.Label("/tmp/r", "genel", "s1", "facts/a.md"),
            er.Label("/tmp/r", "proje", "s2", "facts/x.md"),
            er.Label("/tmp/r", "genel", "s3", "facts/yok.md"),
        ]

    def test_sirali_rank_katman_toplamlari_ve_hit_at_3(self):
        outputs = [
            ["~/.memory/facts/a.md", "~/.memory/facts/b.md"],
            ["~/.memory/facts/x.md"],
            ["~/.memory/facts/baska.md"],
        ]
        it = iter(outputs)
        result = er.evaluate(self._labels(), lambda label: next(it))
        self.assertEqual(result["ranks"], [1, None, None])
        self.assertEqual(result["wrong_layer"], 1)
        self.assertEqual(result["layer_totals"], {"genel": 2, "proje": 1})
        self.assertEqual(result["total"], 3)
        self.assertEqual(result["evaluated"], 3)
        self.assertEqual(result["errors"], 0)
        self.assertEqual(result["hits"], 1)
        self.assertAlmostEqual(result["hit_at_3"], 1 / 3)
        self.assertEqual(result["layers"]["genel"]["total"], 2)
        self.assertEqual(result["layers"]["genel"]["hit_at_3"], 0.5)
        self.assertEqual(result["layers"]["proje"]["wrong_layer"], 1)
        self.assertEqual(result["layers"]["proje"]["hit_at_3"], 0.0)

    def test_hata_ve_bozuk_cikti_kacirma_sayilmaz(self):
        labels = [
            er.Label("/tmp/r", "genel", "s1", "facts/a.md"),
            er.Label("/tmp/r", "genel", "s2", "facts/b.md"),
            er.Label("/tmp/r", "proje", "s3", "facts/c.md"),
        ]
        mapping = {
            "s1": ["~/.memory/facts/a.md"],
            "s2": None,
            "s3": ["/abs/facts/c.md"],  # mutlak proje yolu -> bozuk cikti
        }
        result = er.evaluate(labels, lambda label: mapping[label.query])
        self.assertEqual(result["ranks"], [1, None, None])
        self.assertEqual(result["total"], 3)
        self.assertEqual(result["evaluated"], 1)
        self.assertEqual(result["errors"], 2)
        self.assertEqual(result["hits"], 1)
        self.assertEqual(result["hit_at_3"], 1.0)
        self.assertEqual(result["layers"]["genel"]["errors"], 1)
        self.assertEqual(result["layers"]["genel"]["evaluated"], 1)
        self.assertEqual(result["layers"]["proje"]["errors"], 1)
        self.assertEqual(result["layers"]["proje"]["evaluated"], 0)
        self.assertIsNone(result["layers"]["proje"]["hit_at_3"])

    def test_hic_degerlendirilen_yoksa_oran_null(self):
        labels = [er.Label("/tmp/r", "genel", "s1", "facts/a.md")]
        result = er.evaluate(labels, lambda label: None)
        self.assertEqual(result["ranks"], [None])
        self.assertEqual(result["evaluated"], 0)
        self.assertIsNone(result["hit_at_3"])
        self.assertEqual(result["errors"], 1)

    def test_ozel_genel_onek_degerlendirmede_kullanilir(self):
        labels = [er.Label("/tmp/r", "genel", "s1", "facts/x.md")]
        result = er.evaluate(
            labels,
            lambda label: ["~/bellek/facts/x.md"],
            global_prefix="~/bellek/",
        )
        self.assertEqual(result["ranks"], [1])
        self.assertEqual(result["wrong_layer"], 0)
        self.assertEqual(result["errors"], 0)

    def test_cikti_kisisel_sorgu_ve_yol_sizdirmaz(self):
        secret_query = "gizli sentetik sorgu 987"
        secret_repo = "/tmp/gizli-repo-987"
        secret_expected = "facts/gizli-not-987.md"
        labels = [
            er.Label(secret_repo, "genel", secret_query, secret_expected)
        ]
        result = er.evaluate(
            labels,
            lambda label: [f"~/.memory/{secret_expected}"],
        )
        dumped = json.dumps(result, ensure_ascii=False)
        for secret in (
            secret_query,
            secret_repo,
            secret_expected,
            "~/.memory/",
            "facts/",
        ):
            self.assertNotIn(secret, dumped)


class RunSearchTests(unittest.TestCase):
    def _write_script(self, directory: Path, body: str) -> Path:
        path = directory / "fake_ctx"
        path.write_text("#!/bin/sh\n" + body, encoding="utf-8")
        os.chmod(path, 0o755)
        return path

    def _run_cli(self, labels, fake_output: str, extra=()):
        with tempfile.TemporaryDirectory() as td:
            root = Path(td)
            repo = root / "repo"
            repo.mkdir()
            fake = self._write_script(root, fake_output)
            labels_path = root / "labels.json"
            labels_path.write_text(json.dumps(labels), encoding="utf-8")
            script = Path(__file__).with_name("eval_recall.py")
            return subprocess.run(
                [
                    sys.executable,
                    str(script),
                    str(labels_path),
                    "--binary",
                    str(fake),
                    *extra,
                ],
                capture_output=True,
                text=True,
                timeout=20,
                check=False,
            )

    def test_binary_komut_sayisini_ve_siralamayi_calisir(self):
        with tempfile.TemporaryDirectory() as td:
            root = Path(td)
            repo = root / "repo"
            repo.mkdir()
            fake = self._write_script(
                root,
                'if [ "$1" = "search" ] && [ "$2" = "sentetik sorgu" ] && '
                '[ "$3" = "--layer" ] && [ "$4" = "proje" ] && '
                '[ "$5" = "--top" ] && [ "$6" = "3" ]; then\n'
                '  printf "%s\\n" "facts/a.md · evrensel · [title] · desc"\n'
                "  exit 0\n"
                "fi\n"
                "exit 9\n",
            )
            hits = er.run_search(
                str(fake), str(repo), "sentetik sorgu", "proje"
            )
            self.assertEqual(hits, ["facts/a.md"])

    def test_binary_sifir_disi_cikis_ve_bozuk_cikti_none_doner(self):
        with tempfile.TemporaryDirectory() as td:
            root = Path(td)
            repo = root / "repo"
            repo.mkdir()
            failing = self._write_script(root, 'echo "HATA: x"\nexit 2\n')
            corrupt_dir = root / "corrupt"
            corrupt_dir.mkdir()
            corrupt = self._write_script(corrupt_dir, 'echo "bozuk"\n')
            self.assertIsNone(
                er.run_search(str(failing), str(repo), "s", "proje")
            )
            self.assertIsNone(
                er.run_search(str(corrupt), str(repo), "s", "proje")
            )
            self.assertIsNone(
                er.run_search(
                    str(root / "yok-boyle-binary"), str(repo), "s", "proje"
                )
            )

    def test_sahte_binary_ile_cli_json_ve_gizlilik(self):
        with tempfile.TemporaryDirectory() as td:
            root = Path(td)
            repo = root / "repo"
            repo.mkdir()
            fake = self._write_script(
                root,
                'printf "%s\\n" "~/.memory/facts/gizli-not-987.md · evrensel · [title] · desc"\n',
            )
            labels_path = root / "labels.json"
            labels_path.write_text(
                json.dumps([
                    {
                        "repo": str(repo),
                        "layer": "genel",
                        "query": "gizli sentetik sorgu 987",
                        "expected": "facts/gizli-not-987.md",
                    }
                ]),
                encoding="utf-8",
            )
            script = Path(__file__).with_name("eval_recall.py")
            proc = subprocess.run(
                [
                    sys.executable,
                    str(script),
                    str(labels_path),
                    "--binary",
                    str(fake),
                ],
                capture_output=True,
                text=True,
                timeout=20,
                check=False,
            )
            self.assertEqual(proc.returncode, 0, proc.stderr)
            data = json.loads(proc.stdout)
            self.assertEqual(data["ranks"], [1])
            self.assertEqual(data["hit_at_3"], 1.0)
            self.assertEqual(data["wrong_layer"], 0)
            for secret in (
                "gizli sentetik sorgu 987",
                str(repo),
                "facts/gizli-not-987.md",
                "~/.memory/",
            ):
                self.assertNotIn(secret, proc.stdout)
                self.assertNotIn(secret, proc.stderr)

    def test_cli_ozel_genel_onek_ile_dogru_sayar(self):
        with tempfile.TemporaryDirectory() as td:
            repo = Path(td) / "repo"
            repo.mkdir()
            proc = self._run_cli(
                [{
                    "repo": str(repo),
                    "layer": "genel",
                    "query": "sentetik sorgu",
                    "expected": "facts/x.md",
                }],
                'printf "%s\\n" "~/bellek/facts/x.md · evrensel · [title] · desc"\n',
                ("--global-prefix", "~/bellek/"),
            )
            self.assertEqual(proc.returncode, 0, proc.stderr)
            data = json.loads(proc.stdout)
            self.assertEqual(data["ranks"], [1])
            self.assertEqual(data["wrong_layer"], 0)
            self.assertEqual(data["hit_at_3"], 1.0)
            self.assertNotIn("~/bellek", proc.stdout)
            self.assertNotIn("~/bellek", proc.stderr)

    def test_cli_guvensiz_genel_onek_reddedilir(self):
        with tempfile.TemporaryDirectory() as td:
            repo = Path(td) / "repo"
            repo.mkdir()
            proc = self._run_cli(
                [{
                    "repo": str(repo),
                    "layer": "genel",
                    "query": "sentetik sorgu",
                    "expected": "facts/x.md",
                }],
                'printf "%s\\n" "~/bellek/facts/x.md · evrensel · [title] · desc"\n',
                ("--global-prefix", "../kacis/"),
            )
            self.assertEqual(proc.returncode, 2)
            self.assertNotIn("kacis", proc.stderr)
            self.assertNotIn("sentetik sorgu", proc.stderr)


if __name__ == "__main__":
    unittest.main()
