import 'dart:convert';
import 'dart:typed_data';

import 'package:dio/dio.dart';

import 'app_localizations.dart';
import 'connection_profile.dart';

class ApiException implements Exception {
  const ApiException(this.message, {this.statusCode});

  final String message;
  final int? statusCode;

  @override
  String toString() => message;
}

class ApiClient {
  static const _reservedHeaders = {'authorization', 'host', 'content-length', 'cookie'};

  ApiClient(ConnectionProfile profile, {this._localeCode = 'en'})
      : _profile = profile,
        _dio = Dio(
          BaseOptions(
            baseUrl: profile.apiBaseUrl,
            connectTimeout: const Duration(seconds: 15),
            receiveTimeout: const Duration(seconds: 30),
            sendTimeout: const Duration(seconds: 30),
            followRedirects: false,
            responseType: ResponseType.json,
          ),
        ) {
    for (final entry in profile.activeHeaders.entries) {
      if (_reservedHeaders.contains(entry.key.trim().toLowerCase())) continue;
      _dio.options.headers[entry.key.trim()] = entry.value.trim();
    }
    if (profile.token.isNotEmpty) {
      _dio.options.headers['Authorization'] = 'Bearer ${profile.token}';
    }
  }

  final ConnectionProfile _profile;
  final String _localeCode;
  final Dio _dio;

  ConnectionProfile get profile => _profile;

  Future<dynamic> get(String path, {Map<String, dynamic>? query}) async {
    return _request(() => _dio.get<dynamic>(path, queryParameters: query));
  }

  Future<dynamic> post(String path, {Object? data}) async {
    return _request(() => _dio.post<dynamic>(path, data: data));
  }

  Future<dynamic> patch(String path, {Object? data}) async {
    return _request(() => _dio.patch<dynamic>(path, data: data));
  }

  Future<dynamic> delete(String path, {Object? data}) async {
    return _request(() => _dio.delete<dynamic>(path, data: data));
  }

  Future<Uint8List> download(String path, {Map<String, dynamic>? query}) async {
    try {
      final response = await _dio.get<List<int>>(
        path,
        queryParameters: query,
        options: Options(responseType: ResponseType.bytes),
      );
      return Uint8List.fromList(response.data ?? const []);
    } on DioException catch (error) {
      throw _fromDio(error);
    }
  }

  Future<dynamic> uploadDatabase(String path, String filePath) async {
    final form = FormData.fromMap({
      'db': await MultipartFile.fromFile(filePath, filename: 's-ui-next.db'),
    });
    return _request(() => _dio.post<dynamic>(path, data: form));
  }

  Future<dynamic> _request(Future<Response<dynamic>> Function() call) async {
    try {
      final response = await call();
      final body = response.data;
      if (body is Map) {
        if (body['success'] == true) return body['data'];
        if (body['success'] == false) {
          throw ApiException(
            body['error']?.toString() ?? body['msg']?.toString() ?? _apiText(_localeCode, 'requestFailed'),
            statusCode: response.statusCode,
          );
        }
        return body;
      }
      throw ApiException(_apiText(_localeCode, 'requestFailed'), statusCode: response.statusCode);
    } on ApiException {
      rethrow;
    } on DioException catch (error) {
      throw _fromDio(error);
    }
  }

  ApiException _fromDio(DioException error) {
    final data = error.response?.data;
    String? message;
    if (data is Map) {
      message = data['error']?.toString() ?? data['msg']?.toString();
    } else if (data is List<int> && data.isNotEmpty) {
      try {
        final decoded = jsonDecode(utf8.decode(data, allowMalformed: true));
        if (decoded is Map) {
          message = decoded['error']?.toString() ?? decoded['msg']?.toString();
        }
      } catch (_) {}
    } else if (data is String && data.trim().startsWith('{')) {
      try {
        final decoded = jsonDecode(data);
        if (decoded is Map) {
          message = decoded['error']?.toString() ?? decoded['msg']?.toString();
        }
      } catch (_) {}
    }
    message ??= switch (error.type) {
      DioExceptionType.connectionTimeout => _apiText(_localeCode, 'connectionTimeout'),
      DioExceptionType.connectionError => _apiText(_localeCode, 'connectionError'),
      DioExceptionType.badCertificate => _apiText(_localeCode, 'badCertificate'),
      DioExceptionType.receiveTimeout || DioExceptionType.sendTimeout => _apiText(_localeCode, 'receiveTimeout'),
      _ => error.message ?? _apiText(_localeCode, 'requestFailed'),
    };
    return ApiException(message, statusCode: error.response?.statusCode);
  }

  static Future<Map<String, dynamic>> login({
    required ConnectionProfile profile,
    required String username,
    required String password,
    String code = '',
    int expiryDays = 30,
    String localeCode = 'en',
  }) async {
    final client = ApiClient(profile.copyWith(token: ''), localeCode: localeCode);
    final result = await client.post('auth/login', data: {
      'username': username,
      'password': password,
      if (code.trim().isNotEmpty) 'code': code.trim(),
      'expiryDays': expiryDays,
    });
    return Map<String, dynamic>.from(result as Map);
  }
}

String _apiText(String locale, String key) => AppLocalizations.tr(locale, 'error.$key');
