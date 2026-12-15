// SPDX-License-Identifier: AGPL-3.0-or-later
// Diphy Relay display, for a Seeed XIAO ESP32 (C3, S3 or C6).
//
// Labs' Relay tool connects to it over Bluetooth LE and writes what Labs is doing:
// alerts and changes (items) and how the station stands (the status). The display
// joins the shack's Wi-Fi and shows it as a web page on the LAN, at
// http://diphy-relay-xxxx.local/. Labs and the LAN never need to reach each other.
//
// Bluetooth: one service with two characteristics.
//   Info   (read)   JSON: who it is, its boot nonce, the newest item it holds, its Wi-Fi.
//   Inbox  (write)  frames in chunks. Each chunk starts with a byte: 1 first, 2 last.
//                   A frame is JSON followed by the first 16 bytes of its HMAC-SHA256,
//                   keyed with SHA-256("diphy-relay:" + link code). The JSON carries
//                   the boot nonce and a sequence number that only grows.
// The same in tools/relay/link/frame.go.
//
// Setup: with no Wi-Fi saved, or after BOOT is held for three seconds, it opens
// its own network "Diphy Relay XXXX setup" with a page that shows the link code
// and takes the Wi-Fi and a name (and, on the XIAO ESP32C6, which antenna to use:
// the one on the board, or one on its U.FL socket; the C3 and S3 only have the socket).

#include <Arduino.h>
#include <ArduinoJson.h>
#include <DNSServer.h>
#include <ESPmDNS.h>
#include <NimBLEDevice.h>
#include <Preferences.h>
#include <WebServer.h>
#include <WiFi.h>
#include <esp_mac.h>
#include <mbedtls/md.h>

#include <deque>
#include <string>

#include "page.h"
#include "setup.h"

#ifndef RELAY_BOOT_PIN
#define RELAY_BOOT_PIN 9
#endif

static const char *FW = "1.2.0";
static const char *SERVICE_UUID = "5bcf0000-3cc4-499a-935e-034325afac79";
static const char *INFO_UUID = "5bcf0001-3cc4-499a-935e-034325afac79";
static const char *INBOX_UUID = "5bcf0002-3cc4-499a-935e-034325afac79";

static const size_t MAX_FRAME = 12 * 1024;  // the largest frame taken
static const size_t KEEP_ITEMS = 60;        // alerts and changes kept
static const size_t MAC_LEN = 16;
static const uint32_t SETUP_FOR_MS = 15 * 60 * 1000;  // then back to normal, if Wi-Fi is saved
static const char *CODE_CHARS = "ABCDEFGHJKMNPQRSTUVWXYZ23456789";  // no 0/O, 1/I/L

Preferences prefs;
WebServer web(80);
DNSServer dns;

String devId, shortId, bleName, hostName, apName;
String ssid, pass, name, code;
bool externalAntenna = false;  // XIAO ESP32C6: the U.FL socket instead of the antenna on the board
uint8_t key[32];
String nonce;
bool setupMode = false;
uint32_t setupSince = 0;
String nets;  // <option>s for the setup page

// What Labs sent. Only loop() touches these.
struct Item {
  int64_t id;
  String key;
  String json;
};
std::deque<Item> items;
int64_t lastId = 0;
String statusJson = "null";
int64_t labsNow = 0;       // Labs' clock at the last frame (Unix seconds)
uint32_t labsAt = 0;       // millis() then
uint32_t lastFrameAt = 0;  // millis() of the last good frame, 0 for never
const char *auth = "none";
int64_t lastSeq = 0;

// Shared with the Bluetooth task.
SemaphoreHandle_t lock;
std::deque<std::string> frames;  // whole frames, for loop()
std::string infoCache = "{}";
volatile bool bleConnected = false;

NimBLECharacteristic *infoChr, *inboxChr;

static String i64(int64_t v) {
  char b[24];
  snprintf(b, sizeof b, "%lld", (long long)v);
  return String(b);
}

static String prettyCode() { return code.substring(0, 4) + "-" + code.substring(4, 8) + "-" + code.substring(8, 12); }

// ---------------------------------------------------------------- Bluetooth

class ServerCB : public NimBLEServerCallbacks {
  void onConnect(NimBLEServer *, NimBLEConnInfo &) override { bleConnected = true; }
  void onDisconnect(NimBLEServer *s, NimBLEConnInfo &, int) override { bleConnected = s->getConnectedCount() > 0; }
};

class InfoCB : public NimBLECharacteristicCallbacks {
  void onRead(NimBLECharacteristic *c, NimBLEConnInfo &) override {
    xSemaphoreTake(lock, portMAX_DELAY);
    c->setValue(infoCache);
    xSemaphoreGive(lock);
  }
};

// Chunks are put together here, in the Bluetooth task, and whole frames handed to loop().
class InboxCB : public NimBLECharacteristicCallbacks {
  std::string part;
  bool open = false;
  std::deque<std::string> &into;
  size_t most, queue;

 public:
  InboxCB(std::deque<std::string> &into, size_t most, size_t queue) : into(into), most(most), queue(queue) {}

  void onWrite(NimBLECharacteristic *c, NimBLEConnInfo &) override {
    NimBLEAttValue v = c->getValue();
    if (v.size() < 1) return;
    uint8_t flag = v[0];
    if (flag & 1) {
      part.clear();
      open = true;
    }
    if (!open) return;
    if (part.size() + v.size() - 1 > most) {
      part.clear();
      open = false;
      return;
    }
    part.append((const char *)v.data() + 1, v.size() - 1);
    if (flag & 2) {
      xSemaphoreTake(lock, portMAX_DELAY);
      if (into.size() < queue) into.push_back(std::move(part));
      xSemaphoreGive(lock);
      part.clear();
      open = false;
    }
  }
};

ServerCB serverCB;
InfoCB infoCB;
InboxCB inboxCB(frames, MAX_FRAME, 8);

static void startBluetooth() {
  NimBLEDevice::init(bleName.c_str());
  NimBLEDevice::setMTU(247);
  NimBLEServer *srv = NimBLEDevice::createServer();
  srv->setCallbacks(&serverCB);
  srv->advertiseOnDisconnect(true);
  NimBLEService *svc = srv->createService(SERVICE_UUID);
  infoChr = svc->createCharacteristic(INFO_UUID, NIMBLE_PROPERTY::READ, 512);
  infoChr->setCallbacks(&infoCB);
  inboxChr = svc->createCharacteristic(INBOX_UUID, NIMBLE_PROPERTY::WRITE | NIMBLE_PROPERTY::WRITE_NR, 512);
  inboxChr->setCallbacks(&inboxCB);

  // The service in the advertisement, the name in the scan response: both do not fit in 31 bytes.
  NimBLEAdvertisementData ad, sr;
  ad.setFlags(BLE_HS_ADV_F_DISC_GEN | BLE_HS_ADV_F_BREDR_UNSUP);
  ad.addServiceUUID(NimBLEUUID(SERVICE_UUID));
  sr.setName(bleName.c_str());
  NimBLEAdvertising *adv = NimBLEDevice::getAdvertising();
  adv->setAdvertisementData(ad);
  adv->setScanResponseData(sr);
  adv->start();
}

static const char *wifiState() {
  if (setupMode) return "setup";
  return WiFi.status() == WL_CONNECTED ? "ok" : "connecting";
}

// updateInfo writes what Info answers; the Bluetooth task only copies it.
static void updateInfo() {
  JsonDocument d;
  d["v"] = 1;
  d["id"] = devId;
  d["name"] = name;
  d["fw"] = FW;
  d["n"] = nonce;
  d["last"] = lastId;
  d["items"] = items.size();
  d["ip"] = WiFi.status() == WL_CONNECTED ? WiFi.localIP().toString() : String();
  d["host"] = hostName + ".local";
  d["wifi"] = wifiState();
  d["auth"] = auth;
  std::string out;
  serializeJson(d, out);
  xSemaphoreTake(lock, portMAX_DELAY);
  infoCache.swap(out);
  xSemaphoreGive(lock);
}

// ---------------------------------------------------------------- frames

static void addItem(JsonObject it) {
  const char *k = it["k"] | "";
  for (const Item &x : items) {
    if (x.key == k) return;  // already here (Labs sends again after a restart)
  }
  Item n;
  n.id = it["id"] | (int64_t)0;
  n.key = k;
  serializeJson(it, n.json);
  if (n.id > lastId) lastId = n.id;
  items.push_back(std::move(n));
  while (items.size() > KEEP_ITEMS) items.pop_front();
}

static void handleFrame(const std::string &f) {
  if (f.size() <= MAC_LEN) return;
  size_t n = f.size() - MAC_LEN;
  uint8_t mac[32];
  mbedtls_md_hmac(mbedtls_md_info_from_type(MBEDTLS_MD_SHA256), key, sizeof key, (const uint8_t *)f.data(), n, mac);
  uint8_t diff = 0;
  for (size_t i = 0; i < MAC_LEN; i++) diff |= mac[i] ^ (uint8_t)f[n + i];
  if (diff) {
    auth = "bad";
    Serial.println("relay: a frame with another link code was refused");
    return;
  }
  JsonDocument doc;
  if (deserializeJson(doc, f.data(), n)) return;
  if (nonce != (doc["n"] | "")) return;  // from before this boot
  int64_t seq = doc["s"] | (int64_t)0;
  if (seq <= lastSeq) return;  // replayed
  lastSeq = seq;
  auth = "ok";
  lastFrameAt = millis();
  if (lastFrameAt == 0) lastFrameAt = 1;
  labsNow = doc["now"] | (int64_t)0;
  labsAt = millis();
  if (doc["status"].is<JsonObject>()) {
    statusJson = "";
    serializeJson(doc["status"], statusJson);
  }
  for (JsonObject it : doc["items"].as<JsonArray>()) addItem(it);
}

// ---------------------------------------------------------------- the web

static void sendFeed() {
  JsonDocument r;
  r["name"] = name;
  r["id"] = devId;
  r["fw"] = FW;
  r["host"] = hostName + ".local";
  r["ip"] = WiFi.localIP().toString();
  r["auth"] = auth;
  r["ble"] = (bool)bleConnected;
  r["heard"] = lastFrameAt ? (int32_t)((millis() - lastFrameAt) / 1000) : -1;
  String head;
  serializeJson(r, head);
  int64_t now = labsNow ? labsNow + (millis() - labsAt) / 1000 : 0;

  String out;
  out.reserve(head.length() + statusJson.length() + items.size() * 320 + 64);
  out += "{\"relay\":";
  out += head;
  out += ",\"now\":";
  out += i64(now);
  out += ",\"status\":";
  out += statusJson;
  out += ",\"items\":[";
  for (auto it = items.rbegin(); it != items.rend(); ++it) {  // newest first
    if (it != items.rbegin()) out += ',';
    out += it->json;
  }
  out += "]}";
  web.sendHeader("Cache-Control", "no-store");
  web.send(200, "application/json", out);
}

static String attr(String s) {
  s.replace("&", "&amp;");
  s.replace("<", "&lt;");
  s.replace("\"", "&quot;");
  return s;
}

static void sendSetup() {
  String p = SETUP_PAGE;
  p.replace("%NAME%", attr(name));
  p.replace("%CODE%", prettyCode());
  p.replace("%BLE%", attr(bleName));
  p.replace("%SSID%", attr(ssid));
  p.replace("%PASSHINT%", pass.length() ? "unchanged if left empty" : "");
  p.replace("%NETS%", nets);
  p.replace("%HOST%", hostName);
#ifdef RELAY_ANTENNA_SWITCH
  p.replace("%ANTENNA%", String("<label for=\"ant\">Antenna</label><select id=\"ant\" name=\"ant\">") +
                             "<option value=\"builtin\"" + (externalAntenna ? "" : " selected") + ">The one on the board</option>" +
                             "<option value=\"external\"" + (externalAntenna ? " selected" : "") + ">An antenna on the U.FL socket</option></select>" +
                             "<div class=\"hint\">For Wi-Fi and Bluetooth both.</div>");
#else
  p.replace("%ANTENNA%", "");
#endif
  web.send(200, "text/html", p);
}

static void saveSetup() {
  String s = web.arg("ssid"), pw = web.arg("pass"), nm = web.arg("name");
  s.trim();
  nm.trim();
  if (s.isEmpty()) {
    web.send(400, "text/plain", "Which Wi-Fi network?");
    return;
  }
  if (pw.isEmpty() && s == ssid) pw = pass;  // left empty: the same password
  prefs.putString("ssid", s);
  prefs.putString("pass", pw);
  prefs.putString("name", nm.isEmpty() ? bleName : nm.substring(0, 40));
  if (web.hasArg("ant")) prefs.putBool("antenna", web.arg("ant") == "external");
  String p = SAVED_PAGE;
  p.replace("%SSID%", attr(s));
  p.replace("%HOST%", hostName);
  web.send(200, "text/html", p);
  delay(1500);
  ESP.restart();
}

static void scanNetworks() {
  nets = "";
  int n = WiFi.scanNetworks();
  for (int i = 0; i < n && i < 20; i++) {
    String s = WiFi.SSID(i);
    if (s.length() && nets.indexOf("\"" + attr(s) + "\"") < 0) nets += "<option value=\"" + attr(s) + "\">";
  }
  WiFi.scanDelete();
}

// ---------------------------------------------------------------- start

static void loadIdentity() {
  uint8_t m[6];
  esp_read_mac(m, ESP_MAC_WIFI_STA);
  char b[8];
  snprintf(b, sizeof b, "%02X%02X%02X", m[3], m[4], m[5]);
  devId = b;
  shortId = devId.substring(2);
  bleName = "Diphy Relay " + shortId;
  hostName = "diphy-relay-" + shortId;
  hostName.toLowerCase();
  apName = bleName + " setup";

  prefs.begin("relay", false);
  code = prefs.getString("code", "");
  if (code.length() != 12) {
    code = "";
    for (int i = 0; i < 12; i++) code += CODE_CHARS[esp_random() % strlen(CODE_CHARS)];
    prefs.putString("code", code);
  }
  ssid = prefs.getString("ssid", "");
  pass = prefs.getString("pass", "");
  name = prefs.getString("name", bleName);
  externalAntenna = prefs.getBool("antenna", false);

  String seed = "diphy-relay:" + code;
  mbedtls_md(mbedtls_md_info_from_type(MBEDTLS_MD_SHA256), (const uint8_t *)seed.c_str(), seed.length(), key);
  char nb[17];
  snprintf(nb, sizeof nb, "%08lx%08lx", (unsigned long)esp_random(), (unsigned long)esp_random());
  nonce = nb;
}

static void startSetup() {
  setupMode = true;
  setupSince = millis();
  WiFi.mode(WIFI_AP_STA);
  scanNetworks();
  WiFi.softAP(apName.c_str());
  dns.start(53, "*", WiFi.softAPIP());
  web.on("/", HTTP_GET, sendSetup);
  web.on("/save", HTTP_POST, saveSetup);
  web.onNotFound([] {  // phones look for a captive portal at all sorts of addresses
    web.sendHeader("Location", "http://" + WiFi.softAPIP().toString() + "/");
    web.send(302, "text/plain", "");
  });
  web.begin();
  Serial.printf("relay: setup on Wi-Fi \"%s\", http://%s/\n", apName.c_str(), WiFi.softAPIP().toString().c_str());
}

static void startStation() {
  WiFi.mode(WIFI_STA);
  WiFi.setHostname(hostName.c_str());
  WiFi.setAutoReconnect(true);
  WiFi.onEvent([](WiFiEvent_t, WiFiEventInfo_t) {
    MDNS.end();
    if (MDNS.begin(hostName.c_str())) MDNS.addService("http", "tcp", 80);
    Serial.printf("relay: on the LAN at http://%s.local/ (%s)\n", hostName.c_str(), WiFi.localIP().toString().c_str());
  }, ARDUINO_EVENT_WIFI_STA_GOT_IP);
  WiFi.begin(ssid.c_str(), pass.c_str());
  web.on("/", HTTP_GET, [] { web.send(200, "text/html", PAGE); });
  web.on("/api/feed", HTTP_GET, sendFeed);
  web.onNotFound([] { web.send(404, "text/plain", "Not here. The page is at /"); });
  web.begin();
}

void setup() {
  Serial.begin(115200);
  pinMode(RELAY_BOOT_PIN, INPUT_PULLUP);
  lock = xSemaphoreCreateMutex();
  loadIdentity();
#ifdef RELAY_ANTENNA_SWITCH
  // The XIAO ESP32C6 switches between its two antennas; the board starts on the built-in one.
  pinMode(WIFI_ENABLE, OUTPUT);
  digitalWrite(WIFI_ENABLE, LOW);
  pinMode(WIFI_ANT_CONFIG, OUTPUT);
  digitalWrite(WIFI_ANT_CONFIG, externalAntenna ? HIGH : LOW);
#endif
  Serial.printf("\nDiphy Relay %s, firmware %s\nrelay: Bluetooth name \"%s\", link code %s\n", devId.c_str(), FW, bleName.c_str(),
                prettyCode().c_str());
#ifdef RELAY_ANTENNA_SWITCH
  Serial.printf("relay: antenna %s\n", externalAntenna ? "on the U.FL socket" : "on the board");
#endif

  bool wantSetup = prefs.getBool("setup", false);
  if (wantSetup) prefs.putBool("setup", false);
  if (ssid.isEmpty() || wantSetup) {
    startSetup();
  } else {
    startStation();
  }
  updateInfo();
  startBluetooth();
}

void loop() {
  // Frames from Labs.
  for (;;) {
    std::string f;
    xSemaphoreTake(lock, portMAX_DELAY);
    if (!frames.empty()) {
      f = std::move(frames.front());
      frames.pop_front();
    }
    xSemaphoreGive(lock);
    if (f.empty()) break;
    handleFrame(f);
    updateInfo();
  }

  if (setupMode) dns.processNextRequest();
  web.handleClient();

  static uint32_t infoAt = 0;
  if (millis() - infoAt > 2000) {  // Wi-Fi comes and goes
    infoAt = millis();
    updateInfo();
  }

  // Hold BOOT for three seconds: back to setup.
  static uint32_t downAt = 0;
  if (digitalRead(RELAY_BOOT_PIN) == LOW) {
    if (!downAt) downAt = millis();
    if (millis() - downAt > 3000) {
      Serial.println("relay: BOOT held, restarting into setup");
      prefs.putBool("setup", true);
      delay(200);
      ESP.restart();
    }
  } else {
    downAt = 0;
  }
  if (setupMode && ssid.length() && millis() - setupSince > SETUP_FOR_MS) ESP.restart();
  delay(2);
}
