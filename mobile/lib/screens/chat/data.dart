part of '../chat_screen.dart';

typedef _Model = ({String profile, String name});

class _Choice {
  const _Choice(this.model, this.label, this.preferred);

  final _Model model;
  final String label;
  final bool preferred;

  static List<_Choice> fromState(Json state) {
    final providers = {
      for (final provider in (state['Providers'] as List? ?? []).whereType<Json>())
        if (provider['Kind'] == 'model') provider['ID'],
    };
    final choices = <_Choice>[];
    for (final profile in (state['Profiles'] as List? ?? []).whereType<Json>()) {
      if (!providers.contains(profile['Provider']) || profile['CanList'] != true) {
        continue;
      }
      final id = profile['ID'] as String;
      for (final name in (profile['Models'] as List? ?? []).whereType<String>()) {
        if (id.isEmpty || name.trim().isEmpty) continue;
        choices.add(_Choice(
          (profile: id, name: name),
          profile['Label'] as String,
          profile['Default'] == true && profile['Selected'] == name,
        ));
      }
    }
    return choices;
  }
}

String _requiredId(dynamic value) {
  if (value is! String || value.isEmpty) {
    throw const FormatException('缺少对话或回复编号');
  }
  return value;
}

class _Thread {
  _Thread(Json data)
      : id = _requiredId(data['ID']),
        title = data['Title'] as String,
        updated = DateTime.fromMillisecondsSinceEpoch((data['Updated'] as int) * 1000),
        model = (
          profile: _requiredId(data['ProfileID']),
          name: data['Model'] as String,
        ),
        active = data['ActiveTurnID'] as String;

  final String id;
  final String title;
  final DateTime updated;
  final _Model model;
  final String active;

  String get subtitle {
    final when = active.isEmpty
        ? '${updated.year}年${updated.month}月${updated.day}日'
        : '正在回答';
    return '$when · ${model.name}';
  }
}

class _Turn {
  _Turn.pending(this.id, this.text)
      : answer = '',
        status = 'running',
        issue = '',
        version = 0;

  _Turn(Json data)
      : id = _requiredId(data['ID']),
        text = data['Text'] as String,
        answer = data['Answer'] as String,
        status = data['Status'] as String,
        issue = data['Issue'] as String,
        version = data['Version'] as int {
    if (version < 1 || !labels.containsKey(status)) {
      throw const FormatException('回复快照无效');
    }
  }

  static const labels = {
    'running': '正在回答',
    'done': '',
    'stopped': '已停止',
    'failed': '回答失败',
    'interrupted': '回答中断',
  };

  final String id;
  final String text;
  final String answer;
  final String status;
  final String issue;
  final int version;

  bool get running => status == 'running';
}

// AppBridge 的业务异常已脱敏。解析失败时不把响应正文带到界面。
String _message(Object error) {
  if (error is FormatException || error is Error) return '收到的对话数据有误';
  return error.toString().replaceFirst(RegExp(r'^Exception: '), '');
}
