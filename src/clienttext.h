#pragma once

#include <QLocale>
#include <QSettings>
#include <QString>

namespace ClientTheme {
inline QString text(const char *zh, const char *en) {
  const QString language = QSettings().value("appearance/language", "system").toString();
  const bool chinese = language == "zh" || (language == "system" && QLocale::system().language() == QLocale::Chinese);
  return QString::fromUtf8(chinese ? zh : en);
}
} // namespace ClientTheme
