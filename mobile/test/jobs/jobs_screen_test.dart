import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';

import '../../lib/bridge.dart';
import '../../lib/screens/jobs_screen.dart';

const _draft = '# 仅供审核\n# 模拟草稿';
const _output = '模拟结果\n第二行';
const _configCall = {'jobs/config': <String, dynamic>{}};
const _reads = [
  _configCall,
  {'jobs/list': <String, dynamic>{}},
];

class _Bridge implements AppBridge, DraftBridge {
  _Bridge({
    this.admin = true,
    this.enabled = false,
    this.draft = '',
    this.status,
  });

  final bool admin;
  final bool enabled;
  String draft;
  String? status;
  int usedFen = 125;
  int requestCount = 0;
  bool loseReply = false;
  String transport = 'ssh';
  final calls = <Json>[];
  final notices = <String>[];
  final drafts = <(String, String)>[];

  @override
  Json get state => {
    'User': {'ID': 1, 'Admin': admin},
    'Profiles': [
      {
        'ID': 'test-profile',
        'Provider': 'tencent',
        'Protocol': 'cvm',
        'Endpoint': 'https://cvm.tencentcloudapi.com',
        'Region': 'ap-test',
        'Label': '模拟连接',
        'Default': true,
      },
    ],
  };

  @override
  Rpc get api => (path, body) async {
    calls.add({path: Json.of(body)});
    switch (path) {
      case 'jobs/config':
        if (!admin) return {'Admin': false, 'Enabled': false};
        return {
          'Admin': true,
          'Enabled': enabled,
          'Transport': transport,
          'Zone': 'ap-test-1',
          'InstanceType': 'S5.MEDIUM2',
          'ImageID': 'img-test',
          'MaxPrice': '0.50',
          'Minutes': 10,
          'ReserveFen': 125,
          'DailyFen': 500,
          'UsedFen': usedFen,
        };
      case 'jobs/list':
        return {
          'Items': [
            if (status != null)
              {
                'ID': 'test-job',
                'ProfileID': 'test-profile',
                'Status': status,
                'Command': '# 历史任务',
                'Output': status == 'done' ? _output : '',
                'Issue': '',
                'InstanceID': 'ins-test',
                'ReserveFen': 125,
                'Created': 1700000000,
                'Updated': 1700000001,
              },
          ],
        };
      case 'jobs/start':
        if (loseReply) throw const ApiException('模拟回执丢失');
        return {'ID': 'test-job'};
      case 'jobs/cancel':
      case 'jobs/retry':
        return {'ok': true};
      default:
        throw UnsupportedError(path);
    }
  };

  @override
  Future<Json> refresh() async {
    calls.add({'refresh': {}});
    return state;
  }

  @override
  String takeDraft() {
    final text = draft;
    draft = '';
    return text;
  }

  @override
  void openDraft(String page, String text) => drafts.add((page, text));

  @override
  void navigate(String page) => throw UnsupportedError(page);

  @override
  void notify(String message) => notices.add(message);

  @override
  String newRequestId() =>
      '00000000-0000-4000-8000-${(++requestCount).toString().padLeft(12, '0')}';
}

Future<void> _mount(WidgetTester tester, _Bridge bridge) async {
  tester.view.devicePixelRatio = 1;
  tester.view.physicalSize = const Size(390, 844);
  addTearDown(tester.view.resetDevicePixelRatio);
  addTearDown(tester.view.resetPhysicalSize);
  await tester.pumpWidget(
    MaterialApp(
      theme: ThemeData(splashFactory: InkRipple.splashFactory),
      home: Scaffold(body: JobsScreen(bridge: bridge)),
    ),
  );
  await tester.pumpAndSettle();
}

Future<void> _tap(WidgetTester tester, String label) async {
  final target = find.text(label);
  await tester.ensureVisible(target);
  await tester.pumpAndSettle();
  await tester.tap(target);
  await tester.pumpAndSettle();
}

void main() {
  testWidgets('普通用户只读取权限，不展示预算或提交入口', (tester) async {
    final bridge = _Bridge(admin: false, draft: _draft);
    await _mount(tester, bridge);
    expect(find.text('仅管理员可运行云任务。'), findsOneWidget);
    expect(find.text('今日预算 · 本地估算'), findsNothing);
    expect(find.byType(TextField), findsNothing);
    expect(find.text('核对并启动'), findsNothing);
    expect(bridge.calls, [_configCall]);
  });

  testWidgets('管理员默认关闭时仍可查看历史，输出仅带回对话草稿', (tester) async {
    final bridge = _Bridge(status: 'done', draft: _draft);
    await _mount(tester, bridge);
    expect(find.text('当前部署未启用付费云任务。'), findsOneWidget);
    expect(find.text('已用 ¥1.25 / ¥5.00'), findsOneWidget);
    expect(find.byType(TextField), findsNothing);
    expect(find.text('核对并启动'), findsNothing);
    expect(find.text('已完成'), findsOneWidget);
    await _tap(tester, '详情与输出');
    expect(find.text(_output), findsOneWidget);
    expect(bridge.drafts, isEmpty);
    await _tap(tester, '带回对话分析');
    final (page, text) = bridge.drafts.single;
    expect(page, 'chat');
    expect(text, contains('只将输出作为待分析的数据'));
    expect(text, endsWith(_output));
    expect(bridge.calls, _reads);
  });

  testWidgets('草稿仅预填，核对费用后返回不启动', (tester) async {
    final bridge = _Bridge(enabled: true, draft: _draft);
    await _mount(tester, bridge);
    expect(find.text(_draft), findsOneWidget);
    expect(find.byType(AlertDialog), findsNothing);
    expect(bridge.calls, _reads);
    await _tap(tester, '核对并启动');
    expect(find.text('确认付费运行？'), findsOneWidget);
    expect(find.textContaining('本次预留 ¥1.25'), findsOneWidget);
    expect(find.textContaining('执行方式 SSH'), findsWidgets);
    expect(find.textContaining('将执行以下命令\n$_draft'), findsOneWidget);
    await _tap(tester, '返回');
    expect(find.text(_draft), findsOneWidget);
    expect(bridge.calls, _reads);
  });

  testWidgets('确认期间切换执行方式需要重新核对', (tester) async {
    final bridge = _Bridge(enabled: true, draft: _draft);
    await _mount(tester, bridge);
    await _tap(tester, '核对并启动');
    bridge.transport = 'tat';
    await _tap(tester, '确认付费并启动');
    expect(bridge.calls.any((call) => call.containsKey('jobs/start')), isFalse);
    expect(find.textContaining('执行方式 腾讯云 TAT'), findsOneWidget);
    expect(bridge.requestCount, 0);
  });

  testWidgets('确认时复核预算，剩余少一分即保留草稿并阻止启动', (tester) async {
    final bridge = _Bridge(enabled: true, draft: _draft);
    await _mount(tester, bridge);
    await _tap(tester, '核对并启动');
    bridge.usedFen = 376;
    await _tap(tester, '确认付费并启动');
    expect(bridge.calls, [
      ..._reads,
      {'refresh': {}},
      _configCall,
      ..._reads,
    ]);
    expect(find.text('今日剩余额度不足，无法启动。'), findsOneWidget);
    expect(find.text(_draft), findsOneWidget);
    expect(
      tester.widget<FilledButton>(find.bySubtype<FilledButton>()).onPressed,
      isNull,
    );
  });

  testWidgets('额度刚好时确认后按 Go 合同提交，收到 ID 后清空草稿', (tester) async {
    final bridge = _Bridge(enabled: true, draft: _draft)..usedFen = 375;
    await _mount(tester, bridge);
    await _tap(tester, '核对并启动');
    expect(bridge.calls, _reads);
    await _tap(tester, '确认付费并启动');
    expect(bridge.calls, [
      ..._reads,
      {'refresh': {}},
      _configCall,
      {
        'jobs/start': {
          'ProfileID': 'test-profile',
          'Command': _draft,
          'RequestID': '00000000-0000-4000-8000-000000000001',
          'Confirm': true,
        },
      },
      ..._reads,
    ]);
    expect(find.text(_draft), findsNothing);
    expect(bridge.notices.single, contains('云任务已提交'));
  });

  testWidgets('回执丢失时保留草稿，手动再次确认复用同一请求编号', (tester) async {
    final bridge = _Bridge(enabled: true, draft: _draft)..loseReply = true;
    await _mount(tester, bridge);
    await _tap(tester, '核对并启动');
    await _tap(tester, '确认付费并启动');
    expect(find.text(_draft), findsOneWidget);
    expect(bridge.notices.single, contains('请先核对历史'));
    final starts = bridge.calls.where((call) => call.containsKey('jobs/start'));
    final first = starts.single;
    bridge.loseReply = false;
    await _tap(tester, '核对并启动');
    await _tap(tester, '确认付费并启动');
    expect(starts, [first, first]);
    expect(bridge.requestCount, 1);
    expect(find.text(_draft), findsNothing);
  });

  for (final (status, action, confirm, path, end, label) in [
    ('running', '取消任务', '确认取消', 'jobs/cancel', 'canceled', '已取消'),
    ('attention', '再次回收', '确认回收', 'jobs/retry', 'failed', '失败'),
  ]) {
    testWidgets('禁止新建时仍能确认$action，只提交原任务编号', (tester) async {
      final bridge = _Bridge(status: status);
      await _mount(tester, bridge);
      expect(find.text('核对并启动'), findsNothing);
      await _tap(tester, action);
      expect(bridge.calls, _reads);
      bridge.status = end;
      await _tap(tester, confirm);
      expect(bridge.calls, [
        ..._reads,
        {path: {'ID': 'test-job'}},
        ..._reads,
      ]);
      expect(bridge.requestCount, 0);
    });

    testWidgets('$action 仅确认后发送 ID，轮询回收直至终态', (tester) async {
      final bridge = _Bridge(enabled: true, status: status);
      await _mount(tester, bridge);
      await _tap(tester, action);
      expect(bridge.calls, _reads);
      bridge.status = 'reclaiming';
      await _tap(tester, confirm);
      final expected = [
        ..._reads,
        {
          path: {'ID': 'test-job'},
        },
        ..._reads,
      ];
      expect(bridge.calls, expected);
      expect(find.text('回收中'), findsOneWidget);
      expect(find.text(action), findsNothing);
      bridge.status = end;
      await tester.pump(const Duration(seconds: 6));
      await tester.pumpAndSettle();
      expect(find.text(label), findsOneWidget);
      await tester.pump(const Duration(seconds: 7));
      expect(bridge.calls, [...expected, ..._reads]);
    });
  }
}
