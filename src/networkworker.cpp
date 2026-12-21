#include "networkworker.h"
#include "clienttext.h"
#include "platform.h"
#include <QTimer>
#include <QSslError>
#include <QVariant>
#include <QThread>
#include <memory>

using ClientTheme::text;

NetworkWorker::NetworkWorker(QObject *parent) : QObject(parent) {}

void NetworkWorker::cancelBefore(quint64 generation)
{
    m_generation = generation;
    const auto replies = findChildren<QNetworkReply *>();
    for (auto *reply : replies) {
        if (!reply->property("independent").toBool() && reply->property("generation").toULongLong() < generation)
            reply->abort();
    }
}

void NetworkWorker::send(QNetworkRequest request, QByteArray method, QByteArray body,
                         QString mode, QString address, quint64 generation, Completion completion, bool independent)
{
    if ((!independent && generation < m_generation) || QThread::currentThread()->isInterruptionRequested()) return;
    QString failure;
    const auto proxies = resolveClientProxies(request.url(), mode, address, &failure);
    if (!failure.isEmpty() || proxies.isEmpty()) {
        NetworkResult result;
        result.failure = failure.isEmpty() ? text("系统代理解析失败，请检查代理配置",
                                                  "Failed to resolve the system proxy. Check the proxy configuration.")
                                           : failure;
        completion(result);
        return;
    }
    // The first Windows TLS handshake can block on certificate revocation for
    // longer than 30s; the result is cached and later requests finish quickly.
    // 180s still fits inside the 5-minute login deadline.
    sendResolved(request, method, body, proxies, generation, std::move(completion),
                 QDeadlineTimer(180000), independent);
}

void NetworkWorker::sendResolved(QNetworkRequest request, QByteArray method, QByteArray body,
                                 QList<QNetworkProxy> proxies, quint64 generation,
                                 Completion completion, QDeadlineTimer deadline, bool independent)
{
    if (QThread::currentThread()->isInterruptionRequested()) return;
    auto *manager = new QNetworkAccessManager(this);
    manager->setProxy(proxies.takeFirst());
    connect(manager, &QNetworkAccessManager::sslErrors, manager,
            [](QNetworkReply *reply, const QList<QSslError> &) { reply->ignoreSslErrors(); });
    auto *reply = method == "GET" ? manager->get(request)
                                  : manager->sendCustomRequest(request, method, body);
    reply->setProperty("generation", QVariant::fromValue(generation));
    reply->setProperty("independent", independent);
    auto *timer = new QTimer(reply);
    timer->setSingleShot(true);
    timer->start(int(qMax(qint64(1), deadline.remainingTime())));
    connect(timer, &QTimer::timeout, reply, [reply] {
        reply->setProperty("timedOut", true);
        reply->abort();
    });
    auto responseBody = std::make_shared<QByteArray>();
    reply->setReadBufferSize(64 * 1024);
    connect(reply, &QNetworkReply::readyRead, reply, [reply, responseBody] {
        responseBody->append(reply->readAll());
        if (responseBody->size() > 16 * 1024 * 1024) {
            reply->setProperty("oversized", true);
            reply->abort();
        }
    });
    connect(reply, &QNetworkReply::finished, this,
            [this, reply, manager, generation, completion, responseBody, request, method, body, proxies, deadline, independent] {
        NetworkResult result;
        result.status = reply->attribute(QNetworkRequest::HttpStatusCodeAttribute).toInt();
        result.error = reply->error();
        result.body = *responseBody;
        if (reply->isOpen()) result.body.append(reply->readAll());
        if (reply->property("timedOut").toBool())
            result.failure = text("网络请求超时，请检查网络与代理服务",
                                  "Network request timed out. Check your network and proxy service.");
        if (reply->property("oversized").toBool())
            result.failure = text("站点响应超过大小限制", "The site response exceeds the size limit.");
        manager->deleteLater();
        if (!independent && generation < m_generation) return;
        const bool proxyFailure = result.error >= QNetworkReply::ProxyConnectionRefusedError &&
                                  result.error <= QNetworkReply::UnknownProxyError &&
                                  result.error != QNetworkReply::ProxyAuthenticationRequiredError;
        if (method == "GET" && proxyFailure && result.status == 0 && result.body.isEmpty() &&
            result.failure.isEmpty() && !proxies.isEmpty() && !deadline.hasExpired()) {
            sendResolved(request, method, body, proxies, generation, completion, deadline, independent);
            return;
        }
        completion(result);
    });
}
