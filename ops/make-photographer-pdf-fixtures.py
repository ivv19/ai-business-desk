"""Regenerate synthetic PDF QA files with ReportLab, Pillow and pypdf.

Use a Chinese TrueType font with PDF embedding permissions. On Windows the
default is Deng.ttf. Other environments can pass --font /path/to/font.ttf.
"""

import argparse
import os
from pathlib import Path

from PIL import Image, ImageDraw, ImageFont
from pypdf import PdfReader, PdfWriter
from reportlab.lib.colors import HexColor
from reportlab.lib.pagesizes import A4, landscape
from reportlab.lib.utils import ImageReader
from reportlab.pdfbase import pdfmetrics
from reportlab.pdfbase.ttfonts import TTFont
from reportlab.pdfgen import canvas


EXAMPLES = Path(__file__).resolve().parent.parent / "examples" / "photographer"
TITLE = "外景摄影预约须知"
WIDTH, HEIGHT = landscape(A4)


def draw_text_page(doc, page_number, lines):
    doc.setFillColor(HexColor("#F8FAFC"))
    doc.rect(0, 0, WIDTH, HEIGHT, stroke=0, fill=1)
    doc.setFillColor(HexColor("#20344C"))
    doc.rect(0, HEIGHT - 15, WIDTH, 15, stroke=0, fill=1)
    doc.setFillColor(HexColor("#172A41"))
    doc.setFont("ChinaText", 27)
    doc.drawString(46, HEIGHT - 81, TITLE)
    doc.setFillColor(HexColor("#E9F4F5"))
    doc.roundRect(46, HEIGHT - 183 - 28 * (len(lines) - 1), WIDTH - 92,
                  70 + 28 * (len(lines) - 1), 10, stroke=0, fill=1)
    doc.setFillColor(HexColor("#173E46"))
    for index, line in enumerate(lines):
        line_width = pdfmetrics.stringWidth(line, "ChinaText", 11)
        font_size = min(11, 11 * (WIDTH - 124) / line_width)
        doc.setFont("ChinaText", font_size)
        doc.drawString(61, HEIGHT - 153 - 28 * index, line)
    doc.setStrokeColor(HexColor("#C3D3DD"))
    doc.line(46, 57, WIDTH - 46, 57)
    doc.setFillColor(HexColor("#47657B"))
    doc.setFont("ChinaText", 11)
    doc.drawRightString(WIDTH - 46, 34, f"第 {page_number} 页")


def draw_scanned_page(doc, page_number, lines, font):
    image = Image.new("RGB", (1300, 920), "#f8fafc")
    draw = ImageDraw.Draw(image)
    draw.text((52, 36), TITLE, font=ImageFont.truetype(font, 42), fill="#172a41")
    body_font = ImageFont.truetype(font, 18)
    for index, line in enumerate(lines):
        draw.text((52, 142 + index * 40), line, font=body_font, fill="#173e46")
    draw.text((52, 840), f"第 {page_number} 页", font=body_font, fill="#47657b")
    doc.drawImage(ImageReader(image), 0, 0, WIDTH, HEIGHT)


def write_pdf(path, pages, font):
    doc = canvas.Canvas(str(path), pagesize=(WIDTH, HEIGHT), invariant=1, pageCompression=1)
    doc.setTitle(TITLE)
    for number, (style, lines) in enumerate(pages, 1):
        if style == "text":
            draw_text_page(doc, number, lines)
        elif style == "scan":
            draw_scanned_page(doc, number, lines, font)
        doc.showPage()
    doc.save()


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("fixtures", type=Path, help="where to write the QA variants")
    default_font = Path(os.environ.get("WINDIR", "C:/Windows")) / "Fonts" / "Deng.ttf"
    parser.add_argument("--font", type=Path, default=default_font, help="embedding-capable Chinese TrueType font")
    parser.add_argument("--sample", type=Path, help="also save the clean sample to this path")
    args = parser.parse_args()
    if not args.font.is_file():
        parser.error("provide an embedding-capable Chinese TrueType font using --font")

    original, reschedule = [line for line in (EXAMPLES / "booking-notes.txt").read_text(encoding="utf-8").splitlines()
                            if line.startswith("须知 | ")]
    assert original.startswith("须知 | raw-photos | ") and reschedule.startswith("须知 | reschedule | ")
    revised = reschedule.replace("24 小时", "48 小时")
    contradiction = "须知 | raw-photos | 原片交付 | 提供 RAW 文件。"
    unstructured = "另有例外：夜间拍摄的改期条款需另行签约。"
    cases = {
        "revised.pdf": [("text", [original]), ("text", [revised])],
        "scan.pdf": [("scan", [original])],
        "partial.pdf": [("text", [original]), ("scan", [reschedule])],
        "blank-page.pdf": [("text", [original]), ("blank", [])],
        "unstructured.pdf": [("text", [original]), ("text", [reschedule, unstructured])],
        "conflict.pdf": [("text", [original]), ("text", [contradiction])],
        "cross-document-conflict.pdf": [("text", [contradiction])],
    }

    pdfmetrics.registerFont(TTFont("ChinaText", str(args.font)))
    args.fixtures.mkdir(parents=True, exist_ok=True)
    sample = args.sample or EXAMPLES / "booking-notes.pdf"
    if args.sample:
        write_pdf(sample, [("text", [original]), ("text", [reschedule])], args.font)
    for filename, pages in cases.items():
        write_pdf(args.fixtures / filename, pages, args.font)
    writer = PdfWriter()
    writer.append(sample)
    writer.encrypt("isolated-qa-passphrase")
    writer.write(args.fixtures / "encrypted.pdf")

    for document, policies in ((sample, [original, reschedule]), (args.fixtures / "revised.pdf", [original, revised])):
        reader = PdfReader(document)
        assert len(reader.pages) == 2
        for page, policy in enumerate(policies, 1):
            assert reader.pages[page - 1].extract_text().splitlines() == [TITLE, policy, f"第 {page} 页"]
    assert not PdfReader(args.fixtures / "scan.pdf").pages[0].extract_text().strip()
    assert PdfReader(args.fixtures / "encrypted.pdf").is_encrypted
    print(f"Verified two real pages and {len(cases) + 1} PDF variants.")


if __name__ == "__main__":
    main()
