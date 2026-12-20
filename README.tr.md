# VoiceCast

[English](README.md) | **Türkçe**

Dublaj sanatçıları için yerel çalışan masaüstü stüdyosu. Go, [Wails 3](https://v3.wails.io) ve Svelte 5 ile geliştirildi; tüm ses işleme doğrudan bilgisayarınızda yapılır.

> **Arayüz dili:** Varsayılan olarak İngilizce. Uygulamayı Türkçe kullanmak için kurulum ekranından veya **Ayarlar** menüsünden **Türkçe**'yi seçebilirsiniz; seçim hatırlanır. İngilizce README: [README.md](README.md).

![VoiceCast stüdyosu, varsayılan İngilizce arayüz](docs/voicecast.png)

*Stüdyo, varsayılan İngilizce arayüzle. **Ayarlar** menüsünden **Türkçe**'yi seçerek tüm uygulamayı Türkçe kullanabilirsiniz.*

## Özellikler

- **Aralık seçimi:** Videonun veya sesin yalnızca seçtiğiniz bölümünü analiz eder ya da analiz etmeden doğrudan o aralığı indirip kaydeder.
- **Ses ayrıştırma ve transkript:** Arka plan sesini ayırır, konuşmaları metne döker ve karakterleri otomatik gruplar.
- **Aynı anda konuşanları ayırma:** Çakışan konuşmaları karakter kanallarına böler; tek bir karakteri videoyla senkron dinleyebilirsiniz.
- **Manuel düzenleme:** Replik aralığı, metin ve karakter atamalarını düzenleyebilir, karakter ekleyip birleştirebilirsiniz.
- **Metin çevirisi (isteğe bağlı):** Dublaj metinlerini tek replik, seçili karakterler veya tüm sahne için otomatik çevirebilir, yedeklenen orijinal metne tek tıkla geri dönebilirsiniz.
- **Kayıt, benzerlik ve ses dönüştürme:** Canlı seviye göstergesiyle kayıt alır ya da harici ses yükler, karakterlere ses benzerliğini ölçer ve sesi hedef karaktere dönüştürür.
- **Ses düzenleme ve dışa aktarma:** Kırpma, hız, perde, yankı, gürültü azaltma gibi efektlerle dublajlı video/ses, zaman damgalı metin ve karakter seslerini dışa aktarır.
- **Proje paketleme (.zip):** Seçilen sahneyi, sesleri, kayıtları, metinleri ve kullanılan model bilgisini tek `.zip` dosyasında paylaşır.

## İndirme ve Kurulum

İndirilen pakette ses motorunun tamamı vardır. İlk açılışta uygulama kendi Python ortamını, ses kütüphanelerini ve `ffmpeg`'i kurar, modelleri indirir — hepsi kendi klasörünün içinde. Terminal, Homebrew ya da proje klasörü gerekmez.

### 1. Uygulamayı İndir

- **macOS:** [voicecast.dmg indir](https://github.com/Rhaluk/voicecast/releases/latest/download/voicecast.dmg) — açıp `voicecast.app` uygulamasını **Uygulamalar (`Applications`)** klasörüne sürükleyin.
- **Windows:** [voicecast.exe indir](https://github.com/Rhaluk/voicecast/releases/latest/download/voicecast.exe) — indirip doğrudan çalıştırın.

### 2. İlk Açılış

Mevcut sürüm henüz imzalanmamış ve noterlenmemiştir:

- **macOS:** çift tıklama Gatekeeper tarafından engellenebilir. Uygulamaya sağ tıklayıp **Aç**'ı seçin veya şu komutu çalıştırın:
  ```sh
  xattr -dr com.apple.quarantine /Applications/voicecast.app
  ```
- **Windows:** SmartScreen uyarabilir. **Daha fazla bilgi → Yine de çalıştır** seçin.

Ardından açılan ekranda **Kur**'a basın. Uygulama sırasıyla:

1. Python'u ve ses kütüphanelerini indirir (yaklaşık 1 GB),
2. `ffmpeg`'i kurar (yaklaşık 120 MB),
3. modelleri indirir (yaklaşık 2,4 GB; bu adımı işaretlemeyip ilk analize bırakabilirsiniz).

Bu tek seferlik adım için yaklaşık 4 GB boş disk alanı ayırın ve bağlantıyı açık tutun. Python ve `ffmpeg` uygulamanın kendi klasöründe tutulur:

- **macOS:** `~/Library/Application Support/voicecast/engine`
- **Windows:** `%APPDATA%\voicecast\engine`

Modeller standart Hugging Face ve Torch önbelleklerine gider (`~/.cache/huggingface`, `~/.cache/torch`); böylece daha önce — örneğin aşağıdaki elle kurulumla — indirdikleriniz yeniden kullanılır. **Ayarlar → Ses motoru → Yeniden kur / onar** kurulumu yineler ve yalnızca eksikleri indirir; kayıt aynı klasörde `install.log` olarak tutulur. Motor klasörünü silerseniz motor kaldırılır, uygulama bir sonraki açılışta yeniden kurmayı önerir.

### İsteğe bağlı: çakışma dedektörü

Çakışma dedektörü, lisansı kullanıcı başına kabul edildiği için Hugging Face hesabı gerektiren tek modeldir. Uygulama kurulumdan sonra bir kez sorar ve **Ayarlar → Ses motoru** altında yeniden sunar:

1. [Model sayfasını](https://huggingface.co/pyannote/speaker-diarization-community-1) açıp koşulları kabul edin.
2. İndirme token isterse bir [okuma tokeni](https://huggingface.co/settings/tokens) oluşturup uygulamaya yapıştırın.
3. **İndir**'e basın.

Onsuz da her şey çalışır: yalnızca çakışan yerler değil, konuşmanın her saniyesi ayrılır ve bu daha yavaştır. İndirme sürekli başarısız olursa **Bunun yerine Terminal'de yap** seçeneği, uygulamanın çalıştıracağı iki adımı — `hf auth login` ve uygulamayla gelen `engine/prefetch.py` — kopyalama düğmeleriyle gösterir; adımı tümüyle atlayabilirsiniz.

## Geliştirme ve Paketleme

Proje klasöründen çalışırken her şey eskisi gibidir; `VOICECAST_HOME` ve bir `.venv` orada da kullanılabilir. Kaynak koddan çalıştırmak veya kendi `.dmg` / `.exe` paketinizi üretmek için Go 1.26+, Node 20.19+ (veya 22.12+) ve [Wails 3 CLI](https://v3.wails.io) gerekir:

```sh
go install github.com/wailsapp/wails/v3/cmd/wails3@latest
wails3 dev                       # geliştirme modunda çalıştır
wails3 task darwin:package:dmg   # macOS için bin/voicecast.dmg üret
wails3 task windows:build        # Windows için bin/voicecast.exe üret
```

Python tarafını proje klasöründe eskisi gibi kurabilirsiniz:

```sh
brew install ffmpeg uv
uv venv --python 3.12 .venv
uv pip install --python .venv/bin/python -r engine/requirements.txt
uv pip install --python .venv/bin/python --no-deps clearvoice==0.1.2 speechbrain>=1.1
```

## Modeller

Modeller otomatik indirilir — kurulum sırasında ya da ilk analizde; elle kurulacak bir şey yoktur:

- **Demucs** (`htdemucs`, ~84 MB) arka planı ayrıştırır.
- **faster-whisper** (`large-v3-turbo`, ~1,6 GB) konuşmaları metne döker.
- **WeSpeaker ResNet34** (~27 MB) ses izlerini ve ses benzerliğini oluşturur.
- **MossFormer2** (~640 MB) aynı anda konuşanları ayırır.

Bir varsayılan farklıdır: çakışma dedektörü `pyannote/speaker-diarization-community-1` (~34 MB) Hugging Face'te **onay gerektiren (gated)** bir modeldir. Onsuz da analiz çalışır; ancak o zaman yalnızca çakışan yerler değil, konuşmanın her saniyesi ayrılır — çok daha yavaştır ve kimse aynı anda konuşmasa bile ~640 MB'lık MossFormer2 indirilir. Uygulama içinden giriş için yukarıdaki **İsteğe bağlı: çakışma dedektörü** bölümüne bakın.

İsterseniz **Ayarlar** ekranından farklı Hugging Face modellerini veya yerel klasördeki harici modelleri seçebilirsiniz.

| İş | Varsayılan / Desteklenen Araçlar |
| --- | --- |
| Arka plan ayrıştırma | [Demucs](https://github.com/adefossez/demucs) (`htdemucs`) |
| Transkript | [faster-whisper](https://github.com/SYSTRAN/faster-whisper), Hugging Face Transformers (Whisper) |
| Ses izi ve benzerlik | [WeSpeaker ResNet34](https://huggingface.co/pyannote/wespeaker-voxceleb-resnet34-LM), `pyannote/embedding`, [SpeechBrain](https://github.com/speechbrain/speechbrain), ONNX |
| Çakışma ayırma | [MossFormer2](https://huggingface.co/alibabasglab/MossFormer2_SS_16K), [SpeechBrain SepFormer](https://github.com/speechbrain/speechbrain) |
| Ses dönüştürme | [coqui-tts](https://github.com/idiap/coqui-ai-TTS) (kNN-VC, OpenVoice v2, FreeVC) |
| Kesme, efekt, miks | `ffmpeg` |

> Eski `pyannote/embedding` modeli (yalnızca siz seçerseniz kullanılır) de Hugging Face onayı gerektirir.

## Metin Çevirisi (İsteğe Bağlı)

Tüm ses işleme bilgisayarınızda yerel olarak yapılır. Stüdyodaki **Çevir** menüsünü veya replik üzerindeki **Çevir** düğmesini kullandığınızda, **replik metinleri yalnızca Çevir'e bastığınızda seçili servise gönderilir** — arka planda kendiliğinden gönderilmez. Orijinal metinler her replikte yedeklenir ve istediğiniz zaman geri yüklenebilir.

Desteklenen sağlayıcılar (**Ayarlar → Metin çevirisi**):

- **Google Translate** (`client=gtx`, deneysel / resmi olmayan uç nokta, anahtarsız — istek sınırına takılabilir)
- **MyMemory** (ücretsiz, anahtarsız)
- **DeepL API** (Ücretsiz `:fx` ve Pro anahtarlar otomatik algılanır)
- **LibreTranslate** (barındırılan veya yerel sunucu, örn. çevirileri yerel tutmak için `http://localhost:5000`)
- **OpenAI-uyumlu LLM** (OpenAI, Gemini OpenAI uç noktası, OpenRouter veya yerel Ollama / LM Studio)

API anahtarları `settings.json` yerine uygulama veri klasöründe kısıtlı izinli (`0600`) ayrı bir dosyada (`translate-keys.json`) saklanır, arayüze ham olarak geri gönderilmez ve dışa aktarılan `.zip` proje paketlerine eklenmez. Özel adreslerde HTTPS zorunludur (düz HTTP yalnızca `localhost`, `127.0.0.1` ve `::1` için kabul edilir).

## Katkıda bulunma

Hata bildirimi, özellik önerisi ve kod katkıları memnuniyetle karşılanır. Hata bildirirken veya özellik önerirken nelerin gerektiğini ve eklenebilecek popüler modelleri [CONTRIBUTING.md](CONTRIBUTING.md) sayfasında bulabilirsiniz. İngilizce veya Türkçe açılan issue ve pull request'ler kabul edilir.

## Lisans

Bu proje [MIT Lisansı](LICENSE) ile lisanslanmıştır.
