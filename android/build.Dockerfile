# Entorno de compilación de la app de Android: JDK 17, SDK de Android (plataforma 35 y
# build-tools) y Gradle, con huellas fijas. La licencia del SDK la aceptó el dueño del
# proyecto (2026-12-21) para este entorno.
FROM eclipse-temurin:17-jdk-jammy
ARG CLT=commandlinetools-linux-11076708_latest.zip
ARG CLT_SHA256=2d2d50857e4eb553af5a6dc3ad507a17adf43d115264b1afc116f95c92e5e258
ARG GRADLE=8.11.1
ARG GRADLE_SHA256=f397b287023acdba1e9f6fc5ea72d22dd63669d59ed4a289a29b1a76eee151c6
ENV ANDROID_HOME=/opt/android \
    GRADLE_USER_HOME=/cache/gradle
RUN apt-get update \
 && apt-get install -y --no-install-recommends unzip curl \
 && rm -rf /var/lib/apt/lists/* \
 && curl -fsSL -o /tmp/clt.zip "https://dl.google.com/android/repository/$CLT" \
 && echo "$CLT_SHA256  /tmp/clt.zip" | sha256sum -c - \
 && mkdir -p $ANDROID_HOME/cmdline-tools \
 && unzip -q /tmp/clt.zip -d $ANDROID_HOME/cmdline-tools \
 && mv $ANDROID_HOME/cmdline-tools/cmdline-tools $ANDROID_HOME/cmdline-tools/latest \
 && rm /tmp/clt.zip \
 && yes | $ANDROID_HOME/cmdline-tools/latest/bin/sdkmanager --licenses >/dev/null \
 && $ANDROID_HOME/cmdline-tools/latest/bin/sdkmanager "platforms;android-35" "build-tools;35.0.0" >/dev/null \
 && curl -fsSL -o /tmp/gradle.zip "https://services.gradle.org/distributions/gradle-$GRADLE-bin.zip" \
 && echo "$GRADLE_SHA256  /tmp/gradle.zip" | sha256sum -c - \
 && unzip -q /tmp/gradle.zip -d /opt && mv /opt/gradle-$GRADLE /opt/gradle && rm /tmp/gradle.zip \
 && mkdir -p /cache && chmod 1777 /cache
ENV PATH=/opt/gradle/bin:$ANDROID_HOME/build-tools/35.0.0:$PATH
WORKDIR /src
