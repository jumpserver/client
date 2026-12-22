#pragma once
#include "clienttext.h"
#include <QAbstractButton>
#include <QColor>
#include <QComboBox>
#include <QIcon>
#include <QLabel>
#include <QMessageBox>
#include <QString>
namespace ClientTheme {
class MessageBox : public QMessageBox {
public:
  explicit MessageBox(QWidget *parent = nullptr);
  MessageBox(Icon icon, const QString &title, const QString &text,
             StandardButtons buttons = Ok, QWidget *parent = nullptr);
  QSize sizeHint() const override;
};
class ComboBox : public QComboBox {
public:
  explicit ComboBox(QWidget *parent = nullptr);
  void showPopup() override;
};
// Toggle switch used by the local application settings page.
class Switch : public QAbstractButton {
public:
  explicit Switch(QWidget *parent = nullptr);
  QSize sizeHint() const override;
protected:
  void paintEvent(QPaintEvent *event) override;
};
class IconLabel : public QLabel {
public:
  explicit IconLabel(const QString &name, const QSize &iconSize,
                     QWidget *parent = nullptr);
protected:
  void paintEvent(QPaintEvent *event) override;
private:
  QString m_name;
  QSize m_iconSize;
};
// Label that keeps its full text available while eliding to the given width.
class ElidedLabel : public QLabel {
public:
  explicit ElidedLabel(const QString &text = QString(), QWidget *parent = nullptr);
  void setText(const QString &text);
  QSize minimumSizeHint() const override;
protected:
  void resizeEvent(QResizeEvent *event) override;
private:
  void refresh();
  QString m_fullText;
};
struct Colors {
  QColor background, panel, sidebar, text, muted, border, hover, selected,
      accent, softAccent;
};
Colors colors();
QIcon icon(const QString &name, const QColor &color = QColor());
QRect dialogAvailableGeometry(const QWidget *dialog, bool initialPlacement);
void positionDialog(QWidget *dialog, bool initialPlacement, int verticalOffset = 24);
QSize buttonSize(QAbstractButton *button, bool compact = false);
void apply();
} // namespace ClientTheme
