package org.ptunnel.desktop

import com.google.zxing.BarcodeFormat
import com.google.zxing.BinaryBitmap
import com.google.zxing.DecodeHintType
import com.google.zxing.MultiFormatReader
import com.google.zxing.RGBLuminanceSource
import com.google.zxing.common.HybridBinarizer
import java.awt.FileDialog
import java.awt.Frame
import java.io.File
import javax.imageio.ImageIO

/** Asks for a picture file and reads the pair code's QR code in it; null when cancelled or no code is there. */
fun pickQrImage(parent: Frame?): String? {
    val d = FileDialog(parent, "QR", FileDialog.LOAD)
    d.setFilenameFilter { _, name -> name.lowercase().let { n -> listOf(".png", ".jpg", ".jpeg", ".bmp", ".gif").any { n.endsWith(it) } } }
    d.isVisible = true
    val name = d.file ?: return null
    return decodeQr(File(d.directory, name))
}

fun decodeQr(f: File): String? {
    val img = runCatching { ImageIO.read(f) }.getOrNull() ?: return null
    val px = IntArray(img.width * img.height)
    img.getRGB(0, 0, img.width, img.height, px, 0, img.width)
    val bmp = BinaryBitmap(HybridBinarizer(RGBLuminanceSource(img.width, img.height, px)))
    val hints = mapOf(DecodeHintType.POSSIBLE_FORMATS to listOf(BarcodeFormat.QR_CODE), DecodeHintType.TRY_HARDER to true)
    return runCatching { MultiFormatReader().decode(bmp, hints).text.trim() }.getOrNull()
}
