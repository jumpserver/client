#include "appservice.h"
#include "mainwindow.h"
#include "platform.h"
#include "protocollog.h"
#include "replay/localization.h"
#include "theme.h"
#ifdef Q_OS_MACOS
#include "protocol_events.h"
#endif
#include <QApplication>
#include <QDialog>
#include <QFileOpenEvent>
#include <QFile>
#include <QFileInfo>
#include <QIcon>
#include <QLibraryInfo>
#include <QMenu>
#include <QMenuBar>
#include <QMessageBox>
#include <QPointer>
#include <QSettings>
#include <QSystemTrayIcon>
#include <QTimer>
#include <QTemporaryDir>
#include <functional>

#if defined(Q_OS_LINUX)
static bool isKylinOs() {
  QFile release(QStringLiteral("/etc/os-release"));
  if (!release.open(QIODevice::ReadOnly)) return false;
  return release.readAll().contains("ID=kylin");
}

static void preferKylinPlatformTheme() {
  if (!qEnvironmentVariableIsEmpty("QT_QPA_PLATFORMTHEME")) return;
  const QString desktop = qEnvironmentVariable("XDG_CURRENT_DESKTOP");
  const bool ukui = desktop.contains("UKUI", Qt::CaseInsensitive) ||
                    qEnvironmentVariable("DESKTOP_SESSION").compare("ukui", Qt::CaseInsensitive) == 0;
  if (!ukui && !isKylinOs()) return;
  const QString plugin = QLibraryInfo::location(QLibraryInfo::PluginsPath) +
                         QStringLiteral("/platformthemes/libqt5-ukui-platformtheme.so");
  if (!QFileInfo::exists(plugin)) return;
  // Kylin V10's Qt 5.12 falls back to the generic Unix theme when no platform
  // theme is selected, which aborts with GLib >= 2.64 on gsettings teardown.
  qputenv("QT_QPA_PLATFORMTHEME", "ukui");
}
#endif

class ClientApplication : public QApplication {
public:
    using QApplication::QApplication;
    std::function<void(QString)> openUrl;
    std::function<void()> onActivate;
    std::function<void()> onPrepareQuit;
    QStringList queued;
    void receiveUrl(const QString &url) {
        protocolLog(openUrl ? "URL received: routing" : "URL received: queued");
        if (openUrl) openUrl(url); else queued.append(url);
    }
    void prepareQuit() {
        if (m_quitting) return;
        m_quitting = true;
        if (onPrepareQuit) onPrepareQuit();
        QList<QPointer<QDialog>> dialogs;
        for (QWidget *widget : QApplication::topLevelWidgets())
            if (auto *dialog = qobject_cast<QDialog *>(widget);
                dialog && dialog->isVisible())
                dialogs.append(dialog);
        for (const auto &dialog : dialogs)
            if (dialog) dialog->reject();
    }
    void requestQuit() {
        prepareQuit();
        QTimer::singleShot(0, this, [] { QCoreApplication::quit(); });
    }
    bool event(QEvent *event) override {
        if (event->type() == QEvent::Quit) {
            prepareQuit();
            const bool handled = QApplication::event(event);
            if (event->isAccepted())
                QTimer::singleShot(0, this, [] { QCoreApplication::quit(); });
            return handled;
        }
        if (event->type() == QEvent::ApplicationActivate && onActivate)
            onActivate();
        if (event->type() == QEvent::FileOpen) {
            protocolLog("Qt FileOpen event received");
            const QUrl url = static_cast<QFileOpenEvent *>(event)->url();
            // Opaque JMS payloads must never be round-tripped through QUrl.
            // On macOS protocol_events.mm receives the original AppleEvent text.
            if (url.host() == "auth") receiveUrl(url.toString(QUrl::FullyEncoded));
            return true;
        }
        return QApplication::event(event);
    }
private:
    bool m_quitting = false;
};

int main(int argc, char **argv)
{
#if QT_VERSION >= QT_VERSION_CHECK(6, 0, 0)
    // The FFmpeg backend is not part of an offline player's shipped runtime.
# if defined(Q_OS_MACOS)
    qputenv("QT_MEDIA_BACKEND", "darwin");
# elif defined(Q_OS_WIN)
    qputenv("QT_MEDIA_BACKEND", "windows");
# elif defined(Q_OS_LINUX)
    qputenv("QT_MEDIA_BACKEND", "gstreamer");
# endif
#endif
#if defined(Q_OS_LINUX)
    preferKylinPlatformTheme();
#endif
#if QT_VERSION < QT_VERSION_CHECK(6, 0, 0)
    QCoreApplication::setAttribute(Qt::AA_DisableWindowContextHelpButton);
#endif
#if QT_VERSION < QT_VERSION_CHECK(6, 0, 0)
    QCoreApplication::setAttribute(Qt::AA_EnableHighDpiScaling);
    QCoreApplication::setAttribute(Qt::AA_UseHighDpiPixmaps);
#endif
    ClientApplication app(argc, argv);
    protocolLog("Application started");
#ifdef Q_OS_MACOS
    installProtocolEventHandler([&app](const QString &url) { app.receiveUrl(url); });
#endif
    QCoreApplication::setOrganizationName("FIT2CLOUD");
    QCoreApplication::setOrganizationDomain("fit2cloud.com");
    QCoreApplication::setApplicationName("client");
    QApplication::setApplicationDisplayName("OSMClient");
    QCoreApplication::setApplicationVersion(CLIENT_QT_VERSION);
    Replay::installTranslations();
#ifndef Q_OS_MACOS
    QApplication::setWindowIcon(QIcon(QStringLiteral(":/icons/icon.png")));
#endif
    const bool smoke = app.arguments().contains("--smoke-test");
    QTemporaryDir smokeDirectory;
    if (smoke) {
        QSettings::setDefaultFormat(QSettings::IniFormat);
        QSettings::setPath(QSettings::IniFormat, QSettings::UserScope, smokeDirectory.path());
    }
    SingleInstance instance(nullptr, smoke ? "client-smoke" : QString());
    if (!instance.start(app.arguments())) {
        protocolLog(instance.error().isEmpty() ? "Existing instance notified" : "Single instance initialization failed");
        if (!instance.error().isEmpty()) {
            qCritical("Cannot start client instance");
            return 1;
        }
        return 0;
    }
    ConfigStore config(nullptr, smoke ? smokeDirectory.filePath("config.json") : QString());
    AppearanceStore::initialize(
        smoke ? smokeDirectory.filePath("config.json") : QString());
    AppService service;
    Launcher launcher;
    MainWindow window(&service, &config, &launcher);
    app.onPrepareQuit = [&window] { window.prepareForQuit(); };
    auto raiseWindow = [&window] {
        if (window.windowState().testFlag(Qt::WindowMinimized))
            window.showNormal();
        else
            window.show();
        window.raise();
        window.activateWindow();
        QTimer::singleShot(0, &window, [&window] {
            window.raise();
            window.activateWindow();
        });
    };
#ifdef Q_OS_MACOS
    app.onActivate = [&window, raiseWindow] {
        if (!QApplication::activeWindow() && !window.isVisible()) raiseWindow();
        else if (window.windowState().testFlag(Qt::WindowMinimized)) raiseWindow();
    };
#endif
    auto route = [&window](const QString &url) {
        protocolLog(url.startsWith("jms://", Qt::CaseInsensitive) ? "Routing JMS URL" : "Ignored non-JMS URL");
        if (url.startsWith("jms://", Qt::CaseInsensitive)) window.handleUrl(url);
    };
    app.openUrl = route;
    QObject::connect(&instance, &SingleInstance::message, &window, [&](const QStringList &args) {
        bool routed = false;
        for (const auto &arg : args) if (arg.startsWith("jms://", Qt::CaseInsensitive)) { route(arg); routed = true; }
        if (!routed) raiseWindow();
    });
    using ClientTheme::text;
    auto *appMenu = window.menuBar()->addMenu("OSMClient");
#ifndef Q_OS_MACOS
    window.menuBar()->hide();
#endif
    auto *settings = appMenu->addAction(text("设置", "Settings"), &window, &MainWindow::showSettings);
    settings->setShortcut(QKeySequence(QStringLiteral("Ctrl+,")));
    settings->setMenuRole(QAction::PreferencesRole);
    auto *about = appMenu->addAction(text("关于", "About"), &window, [&] {
        ClientTheme::MessageBox aboutDialog(&window);
        aboutDialog.setIcon(QMessageBox::Information);
        aboutDialog.setWindowTitle(text("关于 OSMClient", "About OSMClient"));
        aboutDialog.setText(
            QStringLiteral("OSMClient %1\nQt %2").arg(CLIENT_QT_VERSION, qVersion()));
        aboutDialog.exec();
    });
    about->setMenuRole(QAction::AboutRole);
    appMenu->addSeparator();
    auto *close = appMenu->addAction(text("关闭窗口", "Close window"), &window, &QWidget::close);
    close->setShortcut(QKeySequence::Close);
    auto *minimize = appMenu->addAction(text("最小化", "Minimize"), &window, &QWidget::showMinimized);
    auto *quit = appMenu->addAction(text("退出", "Quit"), &app, &ClientApplication::requestQuit);
    quit->setShortcut(QKeySequence::Quit);
    quit->setMenuRole(QAction::QuitRole);
    QSystemTrayIcon tray(QIcon(":/icons/icon.png"));
    QMenu trayMenu;
    auto *trayShow = trayMenu.addAction(text("显示窗口", "Show window"), &window, raiseWindow);
    auto *traySettings = trayMenu.addAction(text("设置", "Settings"), &window, &MainWindow::showSettings);
    trayMenu.addSeparator();
    auto *trayQuit = trayMenu.addAction(text("退出", "Quit"), &app, &ClientApplication::requestQuit);
    QObject::connect(&window, &MainWindow::preferencesChanged, &window, [&] {
        settings->setText(text("设置", "Settings"));
        about->setText(text("关于", "About"));
        close->setText(text("关闭窗口", "Close window"));
        minimize->setText(text("最小化", "Minimize"));
        quit->setText(text("退出", "Quit"));
        trayShow->setText(text("显示窗口", "Show window"));
        traySettings->setText(text("设置", "Settings"));
        trayQuit->setText(text("退出", "Quit"));
    });
    if (!smoke && QSystemTrayIcon::isSystemTrayAvailable()) {
        tray.setToolTip("OSMClient"); tray.setContextMenu(&trayMenu); tray.show();
        QObject::connect(&tray, &QSystemTrayIcon::activated, &window, [&](QSystemTrayIcon::ActivationReason why) {
            if (why == QSystemTrayIcon::Trigger || why == QSystemTrayIcon::DoubleClick) raiseWindow();
        });
    }
    window.show();
    QTimer::singleShot(0, &window, [&] {
        for (const auto &url : app.queued) route(url);
        app.queued.clear();
        for (const auto &arg : app.arguments()) if (arg.startsWith("jms://", Qt::CaseInsensitive)) route(arg);
    });
    if (smoke) QTimer::singleShot(500, &app, &QCoreApplication::quit);
    const int result = app.exec();
#ifdef Q_OS_MACOS
    installProtocolEventHandler({});
#endif
    return result;
}
