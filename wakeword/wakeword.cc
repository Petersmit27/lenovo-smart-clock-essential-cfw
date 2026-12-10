// wakeword listens for wake words with microWakeWord models, the way
// ESPHome's micro_wake_word component does, in audio read from stdin:
// 16-bit little endian mono samples at 16 kHz.
//
//   wakeword MODEL CUTOFF WINDOW ARENA STEP [MODEL CUTOFF WINDOW ARENA STEP]...
//
// MODEL is a .tflite file, CUTOFF the probability cutoff from 0 to 1, WINDOW
// the sliding window size, ARENA the tensor arena size and STEP the feature
// step size in ms, all from the model's manifest. All models must have the
// same STEP.
//
// It writes "ready" once the models are loaded, then one line per
// detection: the model's file name without .tflite, the average
// probability over the window and the position in the audio in seconds,
// for example "okay_nabu 0.988 4.64". Errors go to stderr. It exits at the
// end of the input.
#include <grp.h>
#include <sys/prctl.h>
#include <unistd.h>

#include <csignal>
#include <cstdio>
#include <cstdlib>
#include <cstring>
#include <memory>
#include <string>
#include <vector>

#include "frontend.h"
#include "frontend_util.h"
#include "tensorflow/lite/micro/micro_allocator.h"
#include "tensorflow/lite/micro/micro_interpreter.h"
#include "tensorflow/lite/micro/micro_mutable_op_resolver.h"
#include "tensorflow/lite/micro/micro_resource_variable.h"
#include "tensorflow/lite/schema/schema_generated.h"

namespace {

const int kRate = 16000;
const int kFeatures = 40;
// ESPHome blocks detection for this many features after loading and after
// a detection.
const int kMinSlicesBeforeDetection = 100;
// ESPHome uses 1024 bytes on the ESP32; 64-bit pointers need more.
const size_t kVariableArena = 4096;
const uid_t kNobody = 65534;

using Resolver = tflite::MicroMutableOpResolver<20>;

struct Model {
  std::string id;
  std::vector<uint8_t> data;
  std::vector<uint8_t> arena;
  uint8_t variable_arena[kVariableArena];
  std::unique_ptr<tflite::MicroInterpreter> interpreter;
  uint8_t cutoff;
  std::vector<uint8_t> probabilities;
  size_t last = 0;
  int ignore = -kMinSlicesBeforeDetection;
  int stride_step = 0;
  bool fresh = false;
};

bool read_file(const char *path, std::vector<uint8_t> *out) {
  FILE *f = fopen(path, "rb");
  if (!f) return false;
  uint8_t buf[4096];
  size_t n;
  while ((n = fread(buf, 1, sizeof buf, f)) > 0) out->insert(out->end(), buf, buf + n);
  bool ok = !ferror(f);
  fclose(f);
  return ok;
}

std::string model_id(const char *path) {
  std::string id = path;
  size_t slash = id.rfind('/');
  if (slash != std::string::npos) id = id.substr(slash + 1);
  size_t dot = id.rfind(".tflite");
  if (dot != std::string::npos && dot + 7 == id.size()) id.resize(dot);
  return id;
}

// drop_root makes the helper nobody before it parses the models, which
// come from Home Assistant or a browser. The kernel clears the parent death
// signal on the change, so it is set again.
bool drop_root() {
  if (geteuid() != 0) return true;
  pid_t parent = getppid();
  if (setgroups(0, nullptr) != 0 || setgid(kNobody) != 0 || setuid(kNobody) != 0) {
    perror("cannot drop root");
    return false;
  }
  prctl(PR_SET_PDEATHSIG, SIGKILL);
  prctl(PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0);
  return getppid() == parent;
}

bool load(Model *m, const Resolver &resolver, const char *path, double cutoff, int window, int arena) {
  flatbuffers::Verifier verifier(m->data.data(), m->data.size());
  if (!tflite::VerifyModelBuffer(verifier)) {
    fprintf(stderr, "%s: not a TensorFlow Lite model\n", path);
    return false;
  }
  if (cutoff <= 0 || cutoff > 1 || window < 1 || arena < 1) {
    fprintf(stderr, "%s: cutoff, window or arena out of range\n", path);
    return false;
  }
  m->id = model_id(path);
  m->cutoff = (uint8_t) (cutoff * 255);
  m->probabilities.assign(window, 0);
  m->arena.resize(2 * (size_t) arena + 16);
  uint8_t *aligned = (uint8_t *) (((uintptr_t) m->arena.data() + 15) & ~(uintptr_t) 15);
  tflite::MicroAllocator *allocator = tflite::MicroAllocator::Create(m->variable_arena, kVariableArena);
  tflite::MicroResourceVariables *variables = tflite::MicroResourceVariables::Create(allocator, 20);
  m->interpreter.reset(new tflite::MicroInterpreter(tflite::GetModel(m->data.data()), resolver, aligned,
                                                    2 * (size_t) arena, variables));
  if (m->interpreter->AllocateTensors() != kTfLiteOk) {
    fprintf(stderr, "%s: cannot allocate the tensors\n", path);
    return false;
  }
  TfLiteTensor *input = m->interpreter->input(0);
  if (input->dims->size != 3 || input->dims->data[2] != kFeatures || input->type != kTfLiteInt8 ||
      m->interpreter->output(0)->type != kTfLiteUInt8) {
    fprintf(stderr, "%s: not a streaming microWakeWord model\n", path);
    return false;
  }
  return true;
}

// infer follows ESPHome's StreamingModel::perform_streaming_inference and
// WakeWordModel::determine_detected, and reports the average probability
// when the model detects its wake word.
bool infer(Model *m, const int8_t *features, double *average) {
  TfLiteTensor *input = m->interpreter->input(0);
  int stride = input->dims->data[1];
  memcpy(tflite::GetTensorData<int8_t>(input) + kFeatures * m->stride_step, features, kFeatures);
  if (++m->stride_step >= stride) {
    m->stride_step = 0;
    if (m->interpreter->Invoke() != kTfLiteOk) {
      fprintf(stderr, "%s: inference failed\n", m->id.c_str());
      exit(1);
    }
    m->last = (m->last + 1) % m->probabilities.size();
    m->probabilities[m->last] = m->interpreter->output(0)->data.uint8[0];
    m->fresh = true;
  }
  if (m->probabilities[m->last] < m->cutoff) m->ignore = m->ignore + 1 > 0 ? 0 : m->ignore + 1;
  if (!m->fresh || m->ignore < 0) return false;
  m->fresh = false;
  unsigned sum = 0;
  for (uint8_t p : m->probabilities) sum += p;
  if (sum <= (unsigned) m->cutoff * m->probabilities.size()) return false;
  *average = sum / (double) m->probabilities.size() / 255.0;
  for (uint8_t &p : m->probabilities) p = 0;
  m->ignore = -kMinSlicesBeforeDetection;
  return true;
}

}  // namespace

int main(int argc, char **argv) {
  if (argc < 6 || (argc - 1) % 5 != 0) {
    fprintf(stderr, "usage: %s MODEL CUTOFF WINDOW ARENA STEP [MODEL CUTOFF WINDOW ARENA STEP]... < s16le-16khz-mono\n",
            argv[0]);
    return 2;
  }
  static Resolver resolver;
  resolver.AddCallOnce();
  resolver.AddVarHandle();
  resolver.AddReshape();
  resolver.AddReadVariable();
  resolver.AddStridedSlice();
  resolver.AddConcatenation();
  resolver.AddAssignVariable();
  resolver.AddConv2D();
  resolver.AddMul();
  resolver.AddAdd();
  resolver.AddMean();
  resolver.AddFullyConnected();
  resolver.AddLogistic();
  resolver.AddQuantize();
  resolver.AddDepthwiseConv2D();
  resolver.AddAveragePool2D();
  resolver.AddMaxPool2D();
  resolver.AddPad();
  resolver.AddPack();
  resolver.AddSplitV();

  std::vector<std::unique_ptr<Model>> models;
  int step = 0;
  for (int i = 1; i < argc; i += 5) {
    int model_step = atoi(argv[i + 4]);
    if (model_step < 1 || (step != 0 && model_step != step)) {
      fprintf(stderr, "%s: feature step %s ms; all models need the same step\n", argv[i], argv[i + 4]);
      return 2;
    }
    step = model_step;
    models.emplace_back(new Model);
    if (!read_file(argv[i], &models.back()->data)) {
      fprintf(stderr, "%s: cannot read\n", argv[i]);
      return 1;
    }
  }
  if (!drop_root()) return 1;
  for (size_t j = 0; j < models.size(); j++) {
    const char *const *a = argv + 1 + 5 * j;
    if (!load(models[j].get(), resolver, a[0], atof(a[1]), atoi(a[2]), atoi(a[3]))) return 1;
  }

  struct FrontendConfig config;
  config.window.size_ms = 30;
  config.window.step_size_ms = step;
  config.filterbank.num_channels = kFeatures;
  config.filterbank.lower_band_limit = 125.0;
  config.filterbank.upper_band_limit = 7500.0;
  config.noise_reduction.smoothing_bits = 10;
  config.noise_reduction.even_smoothing = 0.025;
  config.noise_reduction.odd_smoothing = 0.06;
  config.noise_reduction.min_signal_remaining = 0.05;
  config.pcan_gain_control.enable_pcan = 1;
  config.pcan_gain_control.strength = 0.95;
  config.pcan_gain_control.offset = 80.0;
  config.pcan_gain_control.gain_bits = 21;
  config.log_scale.enable_log = 1;
  config.log_scale.scale_shift = 6;
  struct FrontendState frontend;
  if (!FrontendPopulateState(&config, &frontend, kRate)) {
    fprintf(stderr, "cannot set up the feature front end\n");
    return 1;
  }

  setvbuf(stdout, nullptr, _IOLBF, 0);
  printf("ready\n");

  int16_t buf[1024];
  size_t have = 0;
  long long consumed = 0;
  int8_t features[kFeatures];
  for (;;) {
    size_t n = fread(buf + have, 2, 1024 - have, stdin);
    if (n == 0) break;
    have += n;
    const int16_t *p = buf;
    while (have > 0) {
      size_t used = 0;
      struct FrontendOutput out = FrontendProcessSamples(&frontend, p, have, &used);
      p += used;
      have -= used;
      consumed += used;
      if (out.size == 0) {
        if (used == 0) break;
        continue;
      }
      for (size_t i = 0; i < out.size; i++) {
        int32_t v = ((out.values[i] * 256) + 333) / 666 - 128;
        features[i] = (int8_t) (v < -128 ? -128 : v > 127 ? 127 : v);
      }
      for (auto &m : models) {
        double average;
        if (infer(m.get(), features, &average)) {
          printf("%s %.3f %.2f\n", m->id.c_str(), average, consumed / (double) kRate);
        }
      }
    }
    if (have > 0) memmove(buf, p, have * 2);
  }
  return 0;
}
